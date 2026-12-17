// Package credentials implements interactive credential submission.
package credentials

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"

	"github.com/spf13/cobra"
	m "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/cli-runtime/pkg/genericclioptions"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/airohq/airo-cli/internal/await"
	"github.com/airohq/airo-cli/internal/generic"
	"github.com/airohq/airo-cli/internal/ui"
	"github.com/airohq/airo-cli/internal/wizard"
)

var requests = schema.GroupVersionResource{Group: "credentials.airohq.dev", Version: "v1alpha1", Resource: "credentialrequests"}
var submissions = schema.GroupVersionResource{Group: "submissions.airohq.dev", Version: "v1alpha1", Resource: "credentialsubmissions"}

func NewCommand(flags *genericclioptions.ConfigFlags, tenant func() string) *cobra.Command {
	cmd := &cobra.Command{Use: "credentialrequest", Aliases: []string{"credentialrequests"}, Short: "Manage credential requests", Args: cobra.NoArgs, RunE: func(c *cobra.Command, _ []string) error { return c.Help() }}
	generic.Own(cmd, schema.GroupKind{Group: requests.Group, Kind: "CredentialRequest"})
	generic.AddBasic(cmd, generic.Commands(flags, requests.Resource+"."+requests.Group)...)
	var stdin bool
	var waiting *await.Options
	setup := &cobra.Command{Use: "setup NAME", Short: "Supply or rotate the requested credentials", Args: cobra.ExactArgs(1),
		ValidArgsFunction: generic.FirstArg(generic.Names(flags, requests.Resource+"."+requests.Group, func() string { return generic.TenantLabel + "=" + tenant() })),
		RunE: func(c *cobra.Command, args []string) error {
			ctx, stop := signal.NotifyContext(c.Context(), os.Interrupt)
			defer stop()
			c.SetContext(ctx)
			cfg, err := flags.ToRESTConfig()
			if err != nil {
				return err
			}
			d, err := client.New(cfg, client.Options{})
			if err != nil {
				return err
			}
			r, err := get(ctx, d, requests.GroupVersion().WithKind("CredentialRequest"), args[0])
			if err != nil {
				return err
			}
			if tenant() == "" || r.GetLabels()[generic.TenantLabel] != tenant() {
				return errors.New("select the request's tenant first")
			}
			out := c.ErrOrStderr()
			fmt.Fprintf(out, "Credential request %s in tenant %s\n", ui.Text(r.GetName()), ui.Text(tenant()))
			showDestination(out, r)
			err = submit(c, d, r, stdin)
			if !stdin && (wizard.Canceled(err) || errors.Is(err, context.Canceled)) {
				ui.Next(out, "Resume setup with:", "airo credentialrequest setup "+r.GetName())
				return nil
			}
			if err == nil {
				fmt.Fprintln(c.OutOrStdout(), ui.NewStyles(c.OutOrStdout()).Succeeded("Credentials stored"))
				return waiting.Wait(ctx, out, d, wizard.WithHeader(c, ""), await.Kind{Noun: "credentialrequest", Resume: "airo credentialrequest setup " + r.GetName(), Refused: []string{"SecretConflict"}}, r)
			}
			return err
		}}
	waiting = await.AddFlags(setup)
	stdinFlag(setup, &stdin)
	ui.Require(ui.Requirements{Capabilities: []string{"credentials"}}, cmd, setup)
	ui.AddCommandGroup(cmd, "credentials", "Credential Commands", setup)
	return cmd
}

func stdinFlag(cmd *cobra.Command, stdin *bool) {
	cmd.Flags().BoolVar(stdin, "from-stdin", false, "Read a JSON object of field values from standard input")
}

func showDestination(out io.Writer, r *unstructured.Unstructured) {
	a, _, _ := unstructured.NestedString(r.Object, "spec", "audience")
	fields := strings.Fields(a)
	owner := m.GetControllerOf(r)
	if len(fields) == 5 && strings.HasPrefix(fields[3], "https://") && owner != nil && owner.Kind == "Provider" && fields[0] == owner.Name && fields[1] == string(owner.UID) {
		fmt.Fprintf(out, "  %s endpoint: %s\n", ui.Text(fields[2]), ui.Text(fields[3]))
	} else if a != "" {
		fmt.Fprintf(out, "  intended use: %s\n", ui.Text(a))
	}
}

func submit(c *cobra.Command, d client.Client, r *unstructured.Unstructured, stdin bool) error {
	w := wizard.WithHeader(c, "")
	if !stdin && w == nil {
		return errors.New("use `--from-stdin` without a terminal")
	}
	obj, err := submission(r, c.InOrStdin(), w, stdin)
	if err != nil {
		return err
	}
	if err = d.Create(c.Context(), obj); err != nil {
		if c.Context().Err() != nil {
			return c.Context().Err()
		}
		return errors.New("credential submission failed, check access and refresh the request")
	}
	return nil
}
func submission(r *unstructured.Unstructured, in io.Reader, w *wizard.Wizard, stdin bool) (*unstructured.Unstructured, error) {
	fields, _, _ := unstructured.NestedSlice(r.Object, "spec", "fields")
	if len(fields) == 0 || r.GetUID() == "" || r.GetResourceVersion() == "" {
		return nil, errors.New("incomplete credential request")
	}
	vals := map[string]string{}
	if stdin {
		d := json.NewDecoder(io.LimitReader(in, 65537))
		if d.Decode(&vals) != nil || d.Decode(new(any)) != io.EOF {
			return nil, errors.New("expected a JSON object of strings")
		}
	}

	for _, raw := range fields {
		f, _ := raw.(map[string]any)
		name, _ := f["name"].(string)
		title, _ := f["displayName"].(string)
		if title == "" {
			title = name
		}
		if !stdin {
			var err error
			if f["type"] == "text" {
				vals[name], err = w.Required(ui.Text(title))
			} else {
				vals[name], err = w.Secret(ui.Text(title))
			}
			if err != nil {
				return nil, err
			}
		}
		if name == "" || vals[name] == "" {
			return nil, errors.New("missing credential field")
		}
	}
	if len(vals) != len(fields) {
		return nil, errors.New("unexpected credential fields")
	}
	values := map[string]any{}
	for k, v := range vals {
		values[k] = v
	}
	return &unstructured.Unstructured{Object: map[string]any{"apiVersion": submissions.GroupVersion().String(), "kind": "CredentialSubmission", "spec": map[string]any{"requestRef": map[string]any{"name": r.GetName(), "uid": string(r.GetUID()), "resourceVersion": r.GetResourceVersion()}, "values": values}}}, nil
}
