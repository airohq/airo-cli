// Package credentials implements interactive credential submission.
package credentials

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/airohq/airo-cli/internal/generic"
	"github.com/airohq/airo-cli/internal/ui"
	"github.com/spf13/cobra"
	"golang.org/x/term"
	"io"
	m "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/cli-runtime/pkg/genericclioptions"
	"k8s.io/client-go/dynamic"
	"os"
	"strings"
)

var requests = schema.GroupVersionResource{Group: "credentials.airohq.dev", Version: "v1alpha1", Resource: "credentialrequests"}
var submissions = schema.GroupVersionResource{Group: "submissions.airohq.dev", Version: "v1alpha1", Resource: "credentialsubmissions"}

func NewCommand(flags *genericclioptions.ConfigFlags, tenant func() string) *cobra.Command {
	cmd := &cobra.Command{Use: "credentialrequest", Aliases: []string{"credentialrequests", "credentials"}, Short: "Manage credential requests", Args: cobra.NoArgs, RunE: func(c *cobra.Command, _ []string) error { return c.Help() }}
	generic.Own(cmd, schema.GroupKind{Group: requests.Group, Kind: "CredentialRequest"})
	generic.AddBasic(cmd, generic.Commands(flags, requests.Resource+"."+requests.Group)...)
	var stdin bool
	set := &cobra.Command{Use: "set NAME", ValidArgsFunction: generic.FirstArg(generic.Names(flags, requests.Resource+"."+requests.Group, func() string { return "airohq.dev/tenant=" + tenant() })), Short: "Supply or rotate the requested credentials", Args: cobra.ExactArgs(1), RunE: func(c *cobra.Command, args []string) error {
		cfg, err := flags.ToRESTConfig()
		if err != nil {
			return err
		}
		d, err := dynamic.NewForConfig(cfg)
		if err != nil {
			return err
		}
		r, err := d.Resource(requests).Get(c.Context(), args[0], m.GetOptions{})
		if err != nil {
			return err
		}
		if tenant() == "" || r.GetLabels()["airohq.dev/tenant"] != tenant() {
			return errors.New("select the request's tenant first")
		}
		a, _, _ := unstructured.NestedString(r.Object, "spec", "audience")
		fmt.Fprintln(c.ErrOrStderr(), ui.Text(tenant()), ui.Text(r.GetName()), ui.Text(a))
		obj, err := submission(r, c.InOrStdin(), c.ErrOrStderr(), stdin)
		if err != nil {
			return err
		}
		if _, err = d.Resource(submissions).Create(c.Context(), obj, m.CreateOptions{}); err != nil {
			return errors.New("credential submission failed, check access and refresh the request")
		}
		fmt.Fprintln(c.OutOrStdout(), "Credentials stored")
		return nil
	}}
	set.Flags().BoolVar(&stdin, "from-stdin", false, "Read a JSON object of field values from standard input")
	ui.Require(ui.Requirements{Capabilities: []string{"credentials"}}, cmd, set)
	ui.AddCommandGroup(cmd, "credentials", "Credential Commands", set)
	return cmd
}
func submission(r *unstructured.Unstructured, in io.Reader, out io.Writer, stdin bool) (*unstructured.Unstructured, error) {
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
	reader := bufio.NewReader(in)
	for _, raw := range fields {
		f, _ := raw.(map[string]any)
		name, _ := f["name"].(string)
		title, _ := f["displayName"].(string)
		if title == "" {
			title = name
		}
		if !stdin {
			file, ok := in.(*os.File)
			if !ok || !term.IsTerminal(int(file.Fd())) {
				return nil, errors.New("use --from-stdin without a terminal")
			}
			fmt.Fprintf(out, "? %s ", ui.Text(title))
			if f["type"] == "text" {
				v, err := reader.ReadString('\n')
				if err != nil {
					return nil, err
				}
				vals[name] = strings.TrimRight(v, "\r\n")
			} else {
				v, err := term.ReadPassword(int(file.Fd()))
				fmt.Fprintln(out)
				if err != nil {
					return nil, err
				}
				vals[name] = string(v)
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
