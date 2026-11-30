package login

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os/exec"
	"slices"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/cli-runtime/pkg/genericclioptions"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"github.com/airohq/airo-cli/internal/picker"
	"github.com/airohq/airo-cli/internal/ui"
)

// run signs in whoever confirms in the browser. That person is the account:
// a new one is added next to the others, and a known one gets its tenants
// written again.
func run(ctx context.Context, in io.Reader, out, prompt io.Writer, flags *genericclioptions.ConfigFlags, p platform, tenant string) error {
	if *flags.Context != "" {
		return errors.New("airo login names its entries after your account and tenants: choose a tenant with --tenant")
	}
	expected := *flags.AuthInfoName
	access := flags.ToRawKubeConfigLoader().ConfigAccess()
	cfg, err := access.GetStartingConfig()
	if err != nil {
		return err
	}
	edit := configEdit{access, cfg.DeepCopy()}
	cluster, o, err := platformOf(cfg, p)
	if err != nil {
		return err
	}

	token, _, err := o.authenticate(ctx, prompt, "")
	if err != nil {
		return err
	}
	account, err := accountName(token.IDToken)
	if err != nil {
		return err
	}
	if expected != "" && account != expected {
		return fmt.Errorf("signed in as %s, not %s: sign in as %s, for example in a private browser window", account, expected, expected)
	}
	o.session = account
	user := execUser(o, "")
	if old := cfg.AuthInfos[account]; old != nil {
		// Someone else's entry, such as a local cluster's: leave it alone.
		if _, err := oidcFrom(old); err != nil {
			return fmt.Errorf("the kubeconfig already has a user named %q that does not sign in through the platform: rename or remove it, then sign in again", account)
		}
		user.LocationOfOrigin, user.Extensions = old.LocationOfOrigin, old.Extensions
	}
	cfg.AuthInfos[account] = user
	source := &clientcmdapi.Context{Cluster: cluster, AuthInfo: account}

	// Ask the API server who the token is. The token is passed directly, so
	// this works before airo is on the PATH for the exec plugin.
	probe := cfg.DeepCopy()
	probe.Contexts[account] = source
	rc, err := clientcmd.NewNonInteractiveClientConfig(*probe, account, &clientcmd.ConfigOverrides{}, access).ClientConfig()
	if err != nil {
		return err
	}
	rc.ExecProvider = nil
	rc.BearerToken = token.IDToken
	who, err := currentUser(ctx, rc)
	if err != nil {
		return fmt.Errorf("signed in, but could not verify your identity: %w", err)
	}
	c, err := dynamic.NewForConfig(rc)
	if err != nil {
		return err
	}

	memberships := tenantsOf(who.Groups)
	for _, t := range memberships {
		name, created, err := contextFor(cfg, source, t)
		if err != nil {
			fmt.Fprintf(prompt, "Skipped tenant %s: %v\n", t, err)
			continue
		}
		if created {
			kctx := cfg.Contexts[name]
			if kctx.Namespace, err = firstProject(ctx, c, t, kctx.Namespace); err != nil {
				return err
			}
		}
	}
	if err := pruneContexts(ctx, cfg, source, memberships, c); err != nil {
		return err
	}

	// Where the account was last: its tenant, or none.
	last, lastTenant := lastContext(user), ""
	if !slices.Contains(contextsOf(cfg, account), last) {
		last = ""
	}
	if last != "" {
		lastTenant, _ = storedTenant(cfg.Contexts[last])
	}
	if tenant == "" && len(memberships) > 0 {
		if !ui.IsTerminal(out) {
			in = nil
		}
		if tenant, err = chooseLoginTenant(ctx, in, prompt, lastTenant, memberships); err != nil {
			return err
		}
	} else if tenant == "" {
		// An account without tenants, such as a platform admin's, returns
		// to the tenant it last selected, or to none.
		tenant = lastTenant
	}
	if tenant != "" {
		if err := selectTenant(ctx, cfg, source, tenant, *flags.Namespace, rc); err != nil {
			return err
		}
	} else {
		name, err := noTenantContext(cfg, source)
		if err != nil {
			return err
		}
		if *flags.Namespace != "" {
			cfg.Contexts[name].Namespace = *flags.Namespace
		}
		makeCurrent(cfg, name)
	}

	path, err := o.cachePath()
	if err != nil {
		return err
	}
	if err := save(path, token); err != nil {
		return err
	}
	if err := edit.save(cfg); err != nil {
		return err
	}
	fmt.Fprintf(out, "Signed in as %s\n", account)
	writeSelection(out, tenant, cfg.Contexts[cfg.CurrentContext].Namespace)
	fmt.Fprintf(out, "  groups:    %s\n", strings.Join(who.Groups, ", "))
	if len(memberships) > 1 {
		fmt.Fprintf(out, "Your tenants: %s. Switch with airo tenant NAME\n", strings.Join(memberships, ", "))
	}
	if all := accounts(cfg); len(all) > 1 {
		fmt.Fprintf(out, "Your accounts: %s. Switch with airo account NAME\n", strings.Join(all, ", "))
	}
	if _, err := exec.LookPath("airo"); err != nil {
		fmt.Fprintln(prompt, "airo is not on your PATH. The kubeconfig runs it by name, so add it there.")
	}
	return nil
}

// platformOf returns the cluster entry and the sign-in settings to sign in
// with: the flags' values, then the current account's, then any account's.
// An address no cluster entry has gets a new entry.
func platformOf(cfg *clientcmdapi.Config, p platform) (string, oidc, error) {
	var source *clientcmdapi.Context
	o, err := oidcOf(cfg, cfg.CurrentContext)
	if err == nil {
		source = cfg.Contexts[cfg.CurrentContext]
	} else if all := accounts(cfg); len(all) > 0 {
		name, _ := accountContext(cfg, all[0])
		source = cfg.Contexts[name]
		o, _ = oidcOf(cfg, name)
	}
	o.session = ""
	if p.issuer != "" {
		o.issuer = p.issuer
	}
	if p.clientID != "" {
		o.clientID = p.clientID
	}

	name := ""
	if source != nil && cfg.Clusters[source.Cluster] != nil {
		name = source.Cluster
	}
	if p.server != "" && (name == "" || cfg.Clusters[name].Server != p.server) {
		name = clusterFor(cfg, p.server)
	}
	if name == "" {
		name = defaultContext
		if cfg.Clusters[name] == nil {
			cfg.Clusters[name] = clientcmdapi.NewCluster()
		}
	}
	cluster := cfg.Clusters[name]
	if p.ca != nil {
		cluster.CertificateAuthority, cluster.CertificateAuthorityData = "", p.ca
	}

	var missing []string
	if cluster.Server == "" {
		missing = append(missing, "--server")
	}
	if o.issuer == "" {
		missing = append(missing, "--issuer")
	}
	if o.clientID == "" {
		missing = append(missing, "--client-id")
	}
	if missing != nil {
		return "", oidc{}, fmt.Errorf("the kubeconfig does not say where the platform is: pass %s, with the values from the platform's admin", strings.Join(missing, ", "))
	}
	return name, o, nil
}

// clusterFor returns the cluster entry with the address, or a new one named
// airo, or after the address's host when airo is taken.
func clusterFor(cfg *clientcmdapi.Config, server string) string {
	for _, name := range slices.Sorted(maps.Keys(cfg.Clusters)) {
		if cfg.Clusters[name].Server == server {
			return name
		}
	}
	name := defaultContext
	if cfg.Clusters[name] != nil {
		name = server
		if u, err := url.Parse(server); err == nil && u.Host != "" {
			name = u.Host
		}
	}
	cluster := clientcmdapi.NewCluster()
	cluster.Server = server
	cfg.Clusters[name] = cluster
	return name
}

// chooseLoginTenant asks which tenant to work in when the person has several,
// with the last one marked. Without a terminal it keeps the last one.
func chooseLoginTenant(ctx context.Context, in io.Reader, prompt io.Writer, last string, memberships []string) (string, error) {
	switch {
	case len(memberships) == 0:
		return "", nil
	case len(memberships) == 1:
		return memberships[0], nil
	case !ui.Interactive(in, prompt):
		if slices.Contains(memberships, last) {
			return last, nil
		}
		return "", fmt.Errorf("choose a tenant with --tenant NAME: %s", strings.Join(memberships, ", "))
	}
	tenant, err := picker.One(ctx, in, prompt, "tenant", memberships, slices.Index(memberships, last))
	if err == nil && tenant == "" {
		err = errors.New("tenant selection canceled")
	}
	return tenant, err
}

// pruneContexts removes the account's contexts that login no longer keeps:
// a tenant's that the account can no longer read, and, once the account has
// tenants, its context without a tenant.
func pruneContexts(ctx context.Context, cfg *clientcmdapi.Config, source *clientcmdapi.Context, memberships []string, c dynamic.Interface) error {
	for _, name := range contextsOf(cfg, source.AuthInfo) {
		kctx := cfg.Contexts[name]
		if !sameSignIn(kctx, source) {
			continue
		}
		tenant, err := storedTenant(kctx)
		switch {
		case err != nil, slices.Contains(memberships, tenant):
			continue
		case tenant == "":
			if len(memberships) > 0 {
				delete(cfg.Contexts, name)
			}
			continue
		}
		// Admin access may come from grants outside customer groups.
		switch err := checkTenant(ctx, c, tenant); {
		case apierrors.IsForbidden(err), apierrors.IsNotFound(err):
			delete(cfg.Contexts, name)
		case err != nil:
			return err
		}
	}
	return nil
}
