package login

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/cli-runtime/pkg/genericclioptions"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"

	"github.com/airohq/airo-cli/internal/generic"
	"github.com/airohq/airo-cli/internal/ui"
)

var tenantResource = schema.GroupVersionResource{Group: "capsule.clastix.io", Version: "v1beta2", Resource: "tenants"}

// NewTenantCommand switches tenants within the account, and shows a
// tenant's solutions and capabilities.
func NewTenantCommand(flags *genericclioptions.ConfigFlags, selection *Selection) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "tenant [NAME|-]",
		Aliases: []string{"tenants"},
		Short:   "Switch between the tenants you can work in",
		Long: `Tenant makes another tenant the one your commands work in, for every later
command of airo and kubectl. It stays in the current account: switch
accounts with airo account. Each tenant remembers its project.

Without a name, choose a tenant from a list. "-" switches back to the
previous tenant of the account. Pass --tenant NAME to another command for a
one-time choice.`,
		Example: `  airo tenant                 # choose from a picker
  airo tenant acme            # switch to the tenant acme
  airo tenant -               # switch back to the previous one
  airo tenant list
  airo tenant view acme       # its solutions and capabilities`,
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: generic.FirstArg(completeTenants(flags)),
		RunE: func(cmd *cobra.Command, args []string) error {
			target := ""
			if len(args) == 1 {
				target = args[0]
			}
			if cmd.Flags().Changed("tenant") {
				if target != "" && target != selection.Tenant {
					return fmt.Errorf("choose one tenant: got %s and %s", target, selection.Tenant)
				}
				target = selection.Tenant
			}
			return switchTenant(cmd.Context(), cmd.OutOrStdout(), flags, target, askFor(cmd, "tenant"))
		},
	}
	view := &cobra.Command{
		Use:   "view [NAME]",
		Short: "Show a tenant's solutions and capabilities",
		Long: `View shows which solutions and capabilities a tenant has enabled. Without a
name it shows the selected tenant, or your only one.`,
		Example:           "  airo tenant view\n  airo tenant view acme",
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: generic.FirstArg(completeTenants(flags)),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := selection.Tenant
			if len(args) == 1 {
				name = args[0]
			}
			return showTenant(cmd.Context(), cmd.OutOrStdout(), flags, name)
		},
	}
	ui.AddCommandGroup(cmd, "tenant", "Tenant Commands", view, newTenantCreate(flags))
	verbs := generic.Commands(flags, cmd.Name())
	for _, verb := range verbs {
		if verb.Name() == "list" {
			verb.Short = "List the tenants you can work in"
			listChoices(verb, func(cmd *cobra.Command) error {
				return listTenants(cmd.Context(), cmd.OutOrStdout(), flags)
			})
		}
	}
	generic.Own(cmd, schema.GroupKind{Group: tenantResource.Group, Kind: "Tenant"})
	generic.AddBasic(cmd, verbs...)
	return cmd
}

// switchTenant makes the account's context for the tenant current. An empty
// target is chosen with ask, and "-" is the account's previous tenant.
func switchTenant(ctx context.Context, out io.Writer, flags *genericclioptions.ConfigFlags, target string, ask func([]string, int) (string, error)) error {
	access := flags.ToRawKubeConfigLoader().ConfigAccess()
	cfg, err := access.GetStartingConfig()
	if err != nil {
		return err
	}
	edit := configEdit{access, cfg.DeepCopy()}
	base := selectedContext(cfg, flags)
	if _, err := oidcOf(cfg, base); err != nil {
		return contextError(base, err)
	}
	source := cfg.Contexts[base]
	current, _ := storedTenant(source)
	store, err := newPreviousIn("tenant", source.AuthInfo)
	if err != nil {
		return err
	}
	if target, err = previousOf("tenant", target, store); err != nil {
		return err
	}
	rc, err := flags.ToRESTConfig()
	if err != nil {
		return err
	}
	if target == "" {
		names, err := tenantNames(ctx, rc)
		if err != nil {
			return err
		}
		if target, err = choose("tenant", "", current, names, ask); err != nil || target == "" {
			return err
		}
	}
	if target == current && *flags.Namespace == "" && base == cfg.CurrentContext {
		alreadyIn(out, "tenant", target)
		return nil
	}
	if err := selectTenant(ctx, cfg, source, target, *flags.Namespace, rc); err != nil {
		return err
	}
	if err := edit.save(cfg); err != nil {
		return err
	}
	AfterSwitch(cfg.CurrentContext)
	if err := rememberPrevious(store, "tenant", current, target); err != nil {
		return err
	}
	writeWhere(out, cfg, cfg.CurrentContext)
	return nil
}

// tenantNames returns the tenants the person can read, sorted: all of them
// for a platform admin. Where the API lists none for them, these are the
// tenants the person is a member of.
func tenantNames(ctx context.Context, rc *rest.Config) ([]string, error) {
	c, err := dynamic.NewForConfig(rc)
	if err != nil {
		return nil, err
	}
	var names []string
	list, err := c.Resource(tenantResource).List(ctx, metav1.ListOptions{})
	switch {
	case err == nil:
		for _, t := range list.Items {
			names = append(names, t.GetName())
		}
	case apierrors.IsForbidden(err):
		who, err := currentUser(ctx, rc)
		if err != nil {
			return nil, err
		}
		names = tenantsOf(who.Groups)
	default:
		return nil, fmt.Errorf("list tenants: %w", err)
	}
	if len(names) == 0 {
		return nil, errors.New("you can work in no tenant: ask the platform's admin for access to one")
	}
	slices.Sort(names)
	return names, nil
}

// listTenants prints the tenants the person can work in, with the project
// each one works in for the account.
func listTenants(ctx context.Context, out io.Writer, flags *genericclioptions.ConfigFlags) error {
	cfg, err := flags.ToRawKubeConfigLoader().ConfigAccess().GetStartingConfig()
	if err != nil {
		return err
	}
	base := selectedContext(cfg, flags)
	if _, err := oidcOf(cfg, base); err != nil {
		return contextError(base, err)
	}
	rc, err := flags.ToRESTConfig()
	if err != nil {
		return err
	}
	names, err := tenantNames(ctx, rc)
	if err != nil {
		return err
	}
	source := cfg.Contexts[base]
	projects := map[string]string{}
	for _, name := range contextsOf(cfg, source.AuthInfo) {
		kctx := cfg.Contexts[name]
		if t, err := storedTenant(kctx); err == nil && t != "" && sameSignIn(kctx, source) {
			projects[t] = kctx.Namespace
		}
	}
	rows := make([]choiceRow, len(names))
	for i, name := range names {
		rows[i] = choiceRow{name, projects[name]}
	}
	current, _ := storedTenant(source)
	return writeChoices(out, "TENANT", "PROJECT", current, rows)
}

func showTenant(ctx context.Context, out io.Writer, flags *genericclioptions.ConfigFlags, name string) error {
	loader, err := identityLoader(flags)
	if err != nil {
		return err
	}
	cfg, err := loader.ClientConfig()
	if err != nil {
		return err
	}
	if name == "" {
		user, err := currentUser(ctx, cfg)
		if err != nil {
			return err
		}
		names := tenantsOf(user.Groups)
		switch len(names) {
		case 0:
			return fmt.Errorf("%s has no tenant membership: use `airo tenant list` to see accessible tenants, then `airo tenant view NAME`", user.Username)
		case 1:
			name = names[0]
		default:
			return fmt.Errorf("you belong to several tenants (%s): name one, as in `airo tenant view NAME`", strings.Join(names, ", "))
		}
	}
	client, err := dynamic.NewForConfig(cfg)
	if err != nil {
		return err
	}
	tenant, err := client.Resource(tenantResource).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("read tenant %s: %w", name, err)
	}
	labels, _, err := unstructured.NestedStringMap(tenant.Object, "metadata", "labels")
	if err != nil {
		return fmt.Errorf("read tenant %s labels: %w", name, err)
	}

	if _, err := fmt.Fprintf(out, "Tenant: %s\n", name); err != nil {
		return err
	}
	if err := writeTenantLabels(out, labels, "solutions.airohq.dev/", "solution"); err != nil {
		return err
	}
	return writeTenantLabels(out, labels, "capabilities.airohq.dev/", "capability")
}

func writeTenantLabels(out io.Writer, labels map[string]string, prefix, kind string) error {
	var names []string
	for key := range labels {
		if name, ok := strings.CutPrefix(key, prefix); ok {
			names = append(names, name)
		}
	}
	if _, err := fmt.Fprintln(out); err != nil {
		return err
	}
	if len(names) == 0 {
		_, err := fmt.Fprintf(out, "No %s labels.\n", kind)
		return err
	}
	slices.Sort(names)
	table := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintf(table, "%s\tSTATE\n", strings.ToUpper(kind))
	for _, name := range names {
		state := "disabled"
		if labels[prefix+name] == "true" {
			state = "enabled"
		}
		fmt.Fprintf(table, "%s\t%s\n", name, state)
	}
	return table.Flush()
}
