// Package login implements airo login, logout, account, tenant and project,
// which write the kubeconfig, and airo credential, the kubeconfig
// exec plugin that hands the signed-in person's token to kubectl and airo.
package login

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/cli-runtime/pkg/genericclioptions"
	clientauthv1 "k8s.io/client-go/pkg/apis/clientauthentication/v1"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"github.com/airohq/airo-cli/internal/generic"
	"github.com/airohq/airo-cli/internal/ui"
)

const (
	execAPIVersion = "client.authentication.k8s.io/v1"
	// A customer's people are in the group customer:<tenant>, and the
	// tenant's first project is <tenant>-default.
	customerGroupPrefix  = "customer:"
	defaultProjectSuffix = "-default"
	// defaultContext is the context of a first sign-in.
	defaultContext = "airo"
)

// platform is where to sign in, from the flags. An empty field means the
// value already in the kubeconfig.
type platform struct {
	server   string
	ca       []byte
	issuer   string
	clientID string
}

// NewCommand returns the login command.
func NewCommand(flags *genericclioptions.ConfigFlags, selection *Selection) *cobra.Command {
	var (
		p      platform
		caData string
		name   string
	)
	cmd := &cobra.Command{
		Use:   "login",
		Short: "Sign in to the platform",
		Long: `Login signs you in through the browser. Whoever confirms the sign-in is
the account: a new account is added next to your others, and signing in
again as a known one refreshes it. airo keeps the tokens in your cache
directory and refreshes them.

Each tenant your account belongs to is added, and each remembers its
project. With several, login asks which one to work in, with the last one
marked. A tenant the account has left is removed. An account without
tenants, such as a platform admin's, works without one until you choose one
with airo tenant NAME.

The first time, pass where the platform is: --server, --issuer, --client-id
and the API server's certificate authority. The platform's admin gives you
the values. Later sign-ins, also as another account, reuse them.

An account is named after your email address. --name gives it a shorter
name, such as admin; signing in again keeps the name, and --name renames it.

To add another account, run airo login again and confirm as that person.
The browser remembers who signed in last, so use a private window.`,
		Example: `  # the first time
  airo login --server https://api.example.com:6443 --certificate-authority ca.crt \
    --issuer https://login.example.com/ --client-id abc123

  airo login                              # sign in again, or as another account
  airo login --tenant acme                # choose a tenant when signing in
  airo login --name admin                 # name the account admin
  airo login --account anna@example.com   # sign in again as this account only`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var err error
			p.server = *flags.APIServer
			if p.ca, err = readCA(*flags.CAFile, caData); err != nil {
				return err
			}
			return run(cmd.Context(), cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr(), flags, p, name, selection.Tenant)
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "the account's name on this machine; the default is your email address")
	cmd.Flags().StringVar(&p.issuer, "issuer", "", "the OIDC issuer's URL, for the first sign-in")
	cmd.Flags().StringVar(&p.clientID, "client-id", "", "the OIDC client ID, for the first sign-in")
	cmd.Flags().StringVar(&caData, "certificate-authority-data", "", caDataUsage)
	return cmd
}

const caDataUsage = "the API server's certificate authority as base64, in place of --certificate-authority's file"

// readCA returns the certificate authority from --certificate-authority's
// file or --certificate-authority-data's base64, or nil when neither is set.
func readCA(file, data string) ([]byte, error) {
	switch {
	case data != "" && file != "":
		return nil, errors.New("pass `--certificate-authority` or `--certificate-authority-data`, not both")
	case data != "":
		ca, err := base64.StdEncoding.DecodeString(data)
		if err != nil {
			return nil, fmt.Errorf("`--certificate-authority-data` is not base64: %w", err)
		}
		return ca, nil
	case file != "":
		return os.ReadFile(file)
	}
	return nil, nil
}

// NewCredentialCommand returns the exec plugin that airo login writes into
// the kubeconfig. People do not run it.
func NewCredentialCommand() *cobra.Command {
	var o oidc
	var noSignIn bool
	cmd := &cobra.Command{
		Use:    "credential",
		Short:  "Print the signed-in person's token for kubectl (kubeconfig exec plugin)",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			// stdout is the credential, so the sign-in prompt goes to stderr.
			ctx, prompt := cmd.Context(), cmd.ErrOrStderr()
			if noSignIn {
				// A shell completion waits for this: refresh, but briefly.
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, generic.CompletionTimeout)
				defer cancel()
				prompt = nil
			}
			id, exp, err := o.token(ctx, prompt)
			if err != nil {
				return err
			}
			return json.NewEncoder(cmd.OutOrStdout()).Encode(clientauthv1.ExecCredential{
				TypeMeta: metav1.TypeMeta{APIVersion: execAPIVersion, Kind: "ExecCredential"},
				Status: &clientauthv1.ExecCredentialStatus{
					Token:               id,
					ExpirationTimestamp: &metav1.Time{Time: exp},
				},
			})
		},
	}
	cmd.Flags().StringVar(&o.issuer, "issuer", "", "the OIDC issuer's URL")
	cmd.Flags().StringVar(&o.clientID, "client-id", "", "the OIDC client ID")
	cmd.Flags().StringVar(&o.session, "session", "", "the sign-in whose tokens to use: the context's name")
	cmd.Flags().BoolVar(&noSignIn, strings.TrimPrefix(generic.NoSignInFlag, "--"), false, "fail instead of signing in, as a shell completion needs")
	_ = cmd.MarkFlagRequired("issuer")
	_ = cmd.MarkFlagRequired("client-id")
	return cmd
}

// errNoContext is oidcOf's error for a name the kubeconfig does not have.
var errNoContext = errors.New("the kubeconfig has no context")

// oidcOf reads the sign-in of the context name.
func oidcOf(cfg *clientcmdapi.Config, name string) (oidc, error) {
	kctx := cfg.Contexts[name]
	if kctx == nil {
		return oidc{}, fmt.Errorf("%w %q", errNoContext, name)
	}
	return oidcFrom(cfg.AuthInfos[kctx.AuthInfo])
}

// oidcFrom reads the issuer and client ID from a user's exec plugin: airo
// credential, or kubelogin (kubectl oidc-login) as the platform's admins
// hand it out.
func oidcFrom(user *clientcmdapi.AuthInfo) (oidc, error) {
	var o oidc
	if user != nil && user.Exec != nil {
		for _, arg := range user.Exec.Args {
			key, value, _ := strings.Cut(arg, "=")
			switch key {
			case "--issuer", "--oidc-issuer-url":
				o.issuer = value
			case "--client-id", "--oidc-client-id":
				o.clientID = value
			case "--session":
				o.session = value
			}
		}
	}
	if o.issuer == "" || o.clientID == "" {
		return oidc{}, errors.New("the user does not sign in through the platform")
	}
	return o, nil
}

func execUser(o oidc, origin string) *clientcmdapi.AuthInfo {
	return &clientcmdapi.AuthInfo{
		LocationOfOrigin: origin,
		Exec: &clientcmdapi.ExecConfig{
			APIVersion:      execAPIVersion,
			Command:         "airo",
			Args:            []string{"credential", "--issuer=" + o.issuer, "--client-id=" + o.clientID, "--session=" + o.session},
			InstallHint:     "Install airo: brew install airohq/tap/airo",
			InteractiveMode: clientcmdapi.IfAvailableExecInteractiveMode,
		},
	}
}

// defaultProject is the default project of the first customer group.
func defaultProject(groups []string) string {
	if tenants := tenantsOf(groups); len(tenants) > 0 {
		return tenants[0] + defaultProjectSuffix
	}
	return ""
}

func writeSelection(out io.Writer, tenant, project string) {
	if tenant == "" {
		tenant = "none"
	}
	if project == "" {
		// Only airo's own words are rendered, never a name from the cluster.
		project = ui.NewStyles(out).Message("none (choose one with `airo project`)")
	}
	fmt.Fprintf(out, "Tenant:  %s\nProject: %s\n", tenant, project)
}
