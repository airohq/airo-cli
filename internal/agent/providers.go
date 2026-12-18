package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/signal"
	"slices"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/cli-runtime/pkg/genericclioptions"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/airohq/airo-cli/internal/await"
	"github.com/airohq/airo-cli/internal/choice"
	"github.com/airohq/airo-cli/internal/credentials"
	"github.com/airohq/airo-cli/internal/dryrun"
	"github.com/airohq/airo-cli/internal/generic"
	"github.com/airohq/airo-cli/internal/ui"
	"github.com/airohq/airo-cli/internal/wizard"
)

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

// Kubernetes publishes CRD schemas through OpenAPI without requiring access to CRD objects.
func providerTypes(ctx context.Context, cfg *rest.Config) ([]string, error) {
	d, err := discovery.NewDiscoveryClientForConfig(cfg)
	if err != nil {
		return nil, err
	}
	gvk := credentials.ProviderKind
	data, err := d.RESTClient().Get().AbsPath("/openapi/v3/apis/"+gvk.GroupVersion().String()).SetHeader("Accept", "application/json").DoRaw(ctx)
	if err != nil {
		return nil, fmt.Errorf("read Provider schema: %w", err)
	}
	var doc struct {
		Components struct{ Schemas map[string]map[string]any }
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("decode Provider schema: %w", err)
	}
	for _, schema := range doc.Components.Schemas {
		refs, _, _ := unstructured.NestedSlice(schema, "x-kubernetes-group-version-kind")
		for _, ref := range refs {
			v, _ := ref.(map[string]any)
			if v["group"] == gvk.Group && v["version"] == gvk.Version && v["kind"] == gvk.Kind {
				types, _, _ := unstructured.NestedStringSlice(schema, "properties", "spec", "properties", "type", "enum")
				if len(types) > 0 {
					return types, nil
				}
			}
		}
	}
	return nil, errors.New("the cluster's Provider schema does not list spec.type values")
}

func NewProviderCommand(flags *genericclioptions.ConfigFlags, tenant func() string) *cobra.Command {
	cmd := &cobra.Command{Use: "provider", Aliases: []string{"providers"}, Short: "Manage tenant model providers"}
	generic.Own(cmd, credentials.ProviderKind.GroupKind())
	generic.AddBasic(cmd, generic.Commands(flags, "providers."+credentials.ProviderKind.Group)...)
	var kind, base, ref string
	var aliases map[string]string
	var dry *dryrun.Options
	var waiting *await.Options
	create := &cobra.Command{Use: "create [NAME]", Args: cobra.MaximumNArgs(1), Short: "Create a model provider", RunE: func(c *cobra.Command, args []string) error {
		t := tenant()
		if t == "" {
			return errors.New("select a tenant first")
		}
		ctx, stop := signal.NotifyContext(c.Context(), os.Interrupt)
		defer stop()
		c.SetContext(ctx)
		w := wizard.WithHeader(c, "Creating provider in tenant "+ui.Text(t))
		cfg, err := flags.ToRESTConfig()
		if err != nil {
			return err
		}
		types, err := providerTypes(ctx, cfg)
		if err != nil {
			return err
		}
		if kind == "" {
			if w == nil {
				return fmt.Errorf("pass `--type` with one of %s", strings.Join(types, ", "))
			}
			kind, err = w.Pick("provider type", types)
			if wizard.Canceled(err) || ctx.Err() != nil {
				ui.Next(c.ErrOrStderr(), "No provider created. Start again with:", "airo provider create")
				return nil
			}
			if err != nil {
				return err
			}
		}
		if !slices.Contains(types, kind) {
			return fmt.Errorf("unknown provider type %q, choose one of %s", kind, strings.Join(types, ", "))
		}
		if kind == "OpenAICompatible" && base == "" && w != nil {
			var err error
			base, err = w.Required("HTTPS API base URL, including the version path")
			if wizard.Canceled(err) || ctx.Err() != nil {
				ui.Next(c.ErrOrStderr(), "No provider created. Start again with:", "airo provider create")
				return nil
			}
			if err != nil {
				return err
			}
		}
		if err := validateProvider(kind, base); err != nil {
			return err
		}
		n := strings.ToLower(kind)
		if len(args) > 0 {
			n = args[0]
		}
		if !strings.HasPrefix(n, t+"-") {
			n = t + "-" + n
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
		p.SetGroupVersionKind(credentials.ProviderKind)
		p.SetName(n)
		p.SetLabels(map[string]string{"airohq.dev/tenant": t})
		if len(aliases) > 0 {
			if err := unstructured.SetNestedStringMap(p.Object, aliases, "spec", "aliases"); err != nil {
				return err
			}
		}
		if err := cl.Create(c.Context(), p); err != nil {
			if apierrors.IsAlreadyExists(err) {
				return fmt.Errorf("provider %s already exists. Continue with %s", ui.Text(n), ui.Code("airo provider setup "+ui.Text(n)))
			}
			if ctx.Err() != nil {
				ui.Next(c.ErrOrStderr(), "Check whether the provider was created with:", "airo provider get "+ui.Text(n))
				return nil
			}
			return err
		}
		if done, err := dryrun.Finish(cl); done || err != nil {
			return err
		}
		fmt.Fprintf(c.OutOrStdout(), "Created provider %s in tenant %s\n", n, ui.Text(t))
		return credentials.Setup(c, cl, p, t, true, false, waiting)
	}}
	create.Example = "  airo provider create openai --type OpenAI\n  airo provider create local --type OpenAICompatible --base-url https://example.com/v1"
	create.Flags().StringVar(&kind, "type", "", "Account type from the cluster’s Provider schema")
	create.Flags().StringVar(&base, "base-url", "", "HTTPS API base URL (required for OpenAICompatible)")
	create.Flags().StringVar(&ref, "credential-request", "", "Independent credential request name")
	create.Flags().StringToStringVar(&aliases, "alias", nil, "Alias and upstream ID (name=id)")
	dry = dryrun.AddFlags(create)
	waiting = await.AddFlags(create)
	setup := credentials.ProviderSetup(flags, tenant)
	ui.Require(ui.Requirements{Capabilities: []string{"agents", "credentials"}}, cmd, create, setup)
	ui.AddCommandGroup(cmd, "providers", "Provider Commands", create, setup)
	return cmd
}

func validateProvider(kind, base string) error {
	switch kind {
	case "OpenAICompatible":
		if base == "" {
			return errors.New("OpenAICompatible requires `--base-url` with the HTTPS API base path")
		}
	case "OpenAI":
		if base != "" {
			return errors.New("use `--type OpenAICompatible` for a custom OpenAI endpoint")
		}
	case "Typesafe":
		if base != "" {
			return errors.New("Typesafe has a fixed endpoint, omit `--base-url`")
		}
	}
	if base != "" {
		u, err := url.Parse(base)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Port() != "" && u.Port() != "443" {
			return errors.New("use an HTTPS API base URL without credentials, query or fragment")
		}
	}
	return nil
}
