package agent

import (
	"errors"
	"fmt"
	"github.com/airohq/airo-cli/internal/choice"
	"github.com/airohq/airo-cli/internal/dryrun"
	"github.com/airohq/airo-cli/internal/generic"
	"github.com/airohq/airo-cli/internal/ui"
	"github.com/airohq/airo-cli/internal/wizard"
	"github.com/spf13/cobra"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/cli-runtime/pkg/genericclioptions"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sort"
	"strings"
)

var providerGVK = schema.GroupVersionKind{Group: "models.airohq.dev", Version: "v1alpha1", Kind: "Provider"}

const providerLabel = "models.airohq.dev/provider"

func chooseModel(items []unstructured.Unstructured, where, name string, pick choice.Pick) (*unstructured.Unstructured, error) {
	groups := map[string][]unstructured.Unstructured{}
	var names []string
	for _, item := range items {
		provider := item.GetLabels()[providerLabel]
		if provider == "" {
			continue
		}
		if len(groups[provider]) == 0 {
			names = append(names, provider)
		}
		groups[provider] = append(groups[provider], item)
	}
	if name != "" || len(groups) == 0 {
		return choice.Choose(items, models.Kind, where, name, pick)
	}
	sort.Strings(names)
	provider := names[0]
	if len(names) > 1 {
		if pick == nil {
			return nil, fmt.Errorf("multiple providers in %s, pass --model with a ModelConfig name", where)
		}
		var err error
		provider, err = pick("provider", names)
		if err != nil {
			return nil, err
		}
	}
	candidates := groups[provider]
	for i := range candidates {
		if candidates[i].GetAnnotations()["models.airohq.dev/alias"] == "default" {
			return &candidates[i], nil
		}
	}
	if len(candidates) == 1 {
		return &candidates[0], nil
	}
	kind := models.Kind
	kind.Marker = ""
	kind.Note = func(o *unstructured.Unstructured) string {
		return ui.Text(o.GetAnnotations()["airohq.dev/display-name"])
	}
	return choice.Choose(candidates, kind, provider, "", pick)
}
func NewModelCommand(flags *genericclioptions.ConfigFlags) *cobra.Command {
	cmd := &cobra.Command{Use: "model", Aliases: []string{"models"}, Short: "Inspect project models and aliases"}
	generic.AddBasic(cmd, generic.ReadCommands(flags, "modelconfigs."+modelConfigGVK.Group)...)
	ui.Require(needsAgents, cmd)
	return cmd
}
func NewProviderCommand(flags *genericclioptions.ConfigFlags, tenant func() string) *cobra.Command {
	cmd := &cobra.Command{Use: "provider", Aliases: []string{"providers"}, Short: "Manage tenant model providers"}
	generic.Own(cmd, providerGVK.GroupKind())
	generic.AddBasic(cmd, generic.Commands(flags, "providers."+providerGVK.Group)...)
	var kind, base, ref string
	var aliases map[string]string
	var dry *dryrun.Options
	create := &cobra.Command{Use: "create [NAME]", Args: cobra.MaximumNArgs(1), Short: "Create a model provider", RunE: func(c *cobra.Command, args []string) error {
		t := tenant()
		if t == "" {
			return errors.New("select a tenant first")
		}
		if kind == "" {
			w := wizard.WithHeader(c, "Creating provider in tenant "+ui.Text(t))
			if w == nil {
				return errors.New("pass --type Anthropic or OpenAI")
			}
			var err error
			kind, err = w.Pick("provider type", []string{"Anthropic", "OpenAI"})
			if err != nil {
				return err
			}
		}
		if kind != "Anthropic" && kind != "OpenAI" {
			return errors.New("pass --type Anthropic or OpenAI")
		}
		n := strings.ToLower(kind)
		if len(args) > 0 {
			n = args[0]
		}
		if !strings.HasPrefix(n, t+"-") {
			n = t + "-" + n
		}
		cfg, err := flags.ToRESTConfig()
		if err != nil {
			return err
		}
		cl, err := client.New(cfg, client.Options{})
		if err != nil {
			return err
		}
		cl = dry.Client(cl)
		spec := map[string]any{"type": kind}
		if base != "" {
			spec["baseURL"] = base
		}
		if ref != "" {
			spec["credentialRef"] = map[string]any{"name": ref}
		}
		p := &unstructured.Unstructured{Object: map[string]any{"spec": spec}}
		p.SetGroupVersionKind(providerGVK)
		p.SetName(n)
		p.SetLabels(map[string]string{"airohq.dev/tenant": t})
		if len(aliases) > 0 {
			if err := unstructured.SetNestedStringMap(p.Object, aliases, "spec", "aliases"); err != nil {
				return err
			}
		}
		if err := cl.Create(c.Context(), p); err != nil {
			return err
		}
		if done, err := dryrun.Finish(cl); done || err != nil {
			return err
		}
		fmt.Fprintln(c.OutOrStdout(), n)
		if ref == "" {
			fmt.Fprintln(c.ErrOrStderr(), "When the credential request appears, run airo credentials set "+n)
		}
		return nil
	}}
	create.Flags().StringVar(&kind, "type", "", "Anthropic or OpenAI")
	create.Flags().StringVar(&base, "base-url", "", "HTTPS provider endpoint")
	create.Flags().StringVar(&ref, "credential-request", "", "Independent credential request name")
	create.Flags().StringToStringVar(&aliases, "alias", nil, "Alias and upstream ID (name=id)")
	dry = dryrun.AddFlags(create)
	ui.Require(ui.Requirements{Capabilities: []string{"agents", "credentials"}}, cmd, create)
	ui.AddCommandGroup(cmd, "providers", "Provider Commands", create)
	return cmd
}
