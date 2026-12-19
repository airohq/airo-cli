// Tenant contexts share the cluster and user of an account. The namespace on
// each context is that tenant's remembered project.
package login

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/cli-runtime/pkg/genericclioptions"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"github.com/airohq/airo-cli/internal/generic"
)

const tenantLabel = generic.ProjectTenantLabel
const tenantExtension = "airohq.dev/tenant"

func storedTenant(c *clientcmdapi.Context) (string, error) {
	if c == nil || c.Extensions[tenantExtension] == nil {
		return "", nil
	}
	raw, ok := c.Extensions[tenantExtension].(*runtime.Unknown)
	var name string
	if !ok || json.Unmarshal(raw.Raw, &name) != nil || name == "" || len(validation.IsDNS1123Subdomain(name)) != 0 {
		return "", fmt.Errorf("invalid saved tenant in kubeconfig")
	}
	return name, nil
}

// tenantContext finds or prepares, in memory, the context for the tenant in
// the account of the context base. Only commands that persist a selection
// write this config back.
func tenantContext(cfg *clientcmdapi.Config, base, tenant string) (string, bool, error) {
	source := cfg.Contexts[base]
	if source == nil {
		return "", false, fmt.Errorf("select an account with `airo login`")
	}
	return contextFor(cfg, source, tenant)
}

// contextFor finds or prepares the context for the tenant in the account
// and at the platform of source.
func contextFor(cfg *clientcmdapi.Config, source *clientcmdapi.Context, tenant string) (string, bool, error) {
	if problems := validation.IsDNS1123Subdomain(tenant); len(problems) > 0 {
		return "", false, fmt.Errorf("invalid tenant %q: %s", tenant, strings.Join(problems, ", "))
	}
	for _, name := range contextsOf(cfg, source.AuthInfo) {
		if !sameSignIn(cfg.Contexts[name], source) {
			continue
		}
		saved, err := storedTenant(cfg.Contexts[name])
		if err != nil {
			return "", false, err
		}
		if saved == tenant {
			return name, false, nil
		}
	}
	name := newContextName(cfg, source.AuthInfo, tenant)
	if cfg.Contexts[name] != nil {
		return "", false, fmt.Errorf("the kubeconfig already has a context named %q that is not tenant %s of %s", name, tenant, source.AuthInfo)
	}
	c := source.DeepCopy()
	c.Namespace = tenant + defaultProjectSuffix
	setTenant(c, tenant)
	cfg.Contexts[name] = c
	return name, true, nil
}

// sameSignIn reports whether a context is the same account at the same
// platform as source.
func sameSignIn(c, source *clientcmdapi.Context) bool {
	return c != nil && c.Cluster == source.Cluster && c.AuthInfo == source.AuthInfo
}

func setTenant(c *clientcmdapi.Context, tenant string) {
	if c.Extensions == nil {
		c.Extensions = make(map[string]runtime.Object)
	}
	data, _ := json.Marshal(tenant)
	c.Extensions[tenantExtension] = &runtime.Unknown{Raw: data}
}

// Selection belongs to one CLI invocation.
type Selection struct {
	Tenant  string
	project string
}

func selectedContext(cfg *clientcmdapi.Config, flags *genericclioptions.ConfigFlags) string {
	if *flags.Context != "" {
		return *flags.Context
	}
	return cfg.CurrentContext
}

func tenantSelector(tenant string) string {
	if tenant == "" {
		return ""
	}
	return labels.Set{tenantLabel: tenant}.AsSelector().String()
}

func checkTenant(ctx context.Context, c dynamic.Interface, tenant string) error {
	_, err := c.Resource(tenantResource).Get(ctx, tenant, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("read tenant %s: %w", tenant, err)
	}
	return nil
}

// hasProject checks the platform's ownership label even when the caller has
// permission to use projects from more than one tenant.
func hasProject(ctx context.Context, c dynamic.Interface, tenant, project string) (bool, error) {
	if project == "" {
		return false, nil
	}
	ns, err := c.Resource(projectResource).Get(ctx, project, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read project %s: %w", project, err)
	}
	return ns.GetLabels()[tenantLabel] == tenant, nil
}

func requireProject(ctx context.Context, c dynamic.Interface, tenant, project string) error {
	ok, err := hasProject(ctx, c, tenant, project)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("project %q is unavailable in tenant %s: choose one with `airo project list --tenant %s`", project, tenant, tenant)
	}
	return nil
}

func (s *Selection) Resolve(cmd *cobra.Command, args []string, flags *genericclioptions.ConfigFlags) error {
	top := cmd
	for top.Parent() != nil && top.Parent() != cmd.Root() {
		top = top.Parent()
	}
	switch top.Name() {
	case "login", "logout", "account", "credential", "context", "options", "version", "help", "completion", "__complete", "__completeNoDesc":
		return nil
	}
	// These nouns print usage without contacting the platform.
	if cmd == top && (top.Name() == "agent" || top.Name() == "session" || top.Name() == "connection" || top.Name() == "trigger" || top.Name() == "mcp") {
		return nil
	}
	if cmd.CommandPath() == "airo agent skill search" || cmd.CommandPath() == "airo agent skill" {
		return nil
	}
	// A local agent runs the helper at every connection, with its own
	// --context: it reads the kubeconfig and asks the cluster nothing.
	if cmd.CommandPath() == "airo mcp headers" {
		return nil
	}
	if cmd == cmd.Root() && len(args) <= 1 {
		return nil
	}
	cfg, base, created, err := s.fromKubeconfig(flags)
	if err != nil {
		return err
	}
	cmd.SetContext(generic.WithTenant(cmd.Context(), s.Tenant))
	switch top.Name() {
	case "whoami", "tenant", "project", "api-resources", "explain":
		// Tenant and project operations can run before the first project exists.
		return nil
	}
	if created {
		// The account has no context for the tenant: it may be another
		// account's.
		c, err := selectionClient(flags)
		if err != nil {
			return err
		}
		if err := checkTenant(cmd.Context(), c, s.Tenant); err != nil {
			return tenantAccessError(cfg, cfg.Contexts[base].AuthInfo, s.Tenant, err)
		}
		if *flags.Namespace == "" {
			if s.project, err = firstProject(cmd.Context(), c, s.Tenant, s.project); err != nil {
				return err
			}
		}
	}
	// A Connection belongs to the whole tenant, so it needs no project.
	if top.Name() == "status" || top.Name() == "connection" {
		return nil
	}
	// -A lists every project of the tenant: the list keeps to it
	// (generic.WithTenant), so it needs no project.
	if all, _ := cmd.Flags().GetBool(generic.AllProjectsFlag); all {
		return nil
	}
	if s.Tenant != "" {
		*flags.Namespace = s.project
	}
	if cmd == cmd.Root() {
		namespaced, err := generic.Namespaced(flags, args[0])
		if err != nil && s.Tenant == "" {
			// The command says what is wrong with its arguments.
			return nil
		}
		if err != nil || !namespaced {
			return err
		}
	}
	if top.Name() == "apply" || top.Name() == "create" {
		// The manifest builder checks only the entries that need a project.
		return nil
	}
	return s.CheckProject(cmd.Context(), flags)
}

// fromKubeconfig chooses the account's context, tenant and project from the
// kubeconfig alone. It leaves the tenant empty when none is selected, and
// reports whether the tenant's context is new.
func (s *Selection) fromKubeconfig(flags *genericclioptions.ConfigFlags) (cfg *clientcmdapi.Config, base string, created bool, err error) {
	cfg, err = flags.ToRawKubeConfigLoader().ConfigAccess().GetStartingConfig()
	if err != nil {
		return nil, "", false, err
	}
	if err := selectAccount(cfg, flags); err != nil {
		return nil, "", false, err
	}
	base = selectedContext(cfg, flags)
	// Pin the sign-in for the entire request, including when another
	// terminal switches the kubeconfig's current context mid-command.
	*flags.Context = base
	if s.Tenant == "" {
		s.Tenant, err = storedTenant(cfg.Contexts[base])
		if err != nil || s.Tenant == "" {
			return cfg, base, false, err
		}
	}
	name, created, err := tenantContext(cfg, base, s.Tenant)
	if err != nil {
		return nil, "", false, err
	}
	if !created {
		*flags.Context = name
	}
	s.project = cfg.Contexts[name].Namespace
	if *flags.Namespace != "" {
		s.project = *flags.Namespace
	}
	return cfg, base, created, nil
}

// CompletionScope selects the context and project for a shell completion
// from the kubeconfig alone, without the checks Resolve asks the cluster for,
// and returns the tenant its lists keep to.
func (s *Selection) CompletionScope(flags *genericclioptions.ConfigFlags) (string, error) {
	if _, _, _, err := s.fromKubeconfig(flags); err != nil || s.Tenant == "" {
		return "", err
	}
	*flags.Namespace = s.project
	return s.Tenant, nil
}

// selectAccount turns --account, which is kubectl's --user, into the
// context to use: the account's last one. kubectl's meaning, this context
// with another user, is not airo's.
func selectAccount(cfg *clientcmdapi.Config, flags *genericclioptions.ConfigFlags) error {
	account := *flags.AuthInfoName
	if account == "" {
		return nil
	}
	name, err := accountContext(cfg, account)
	if err != nil {
		return err
	}
	if *flags.Context != "" && cfg.Contexts[*flags.Context] != nil && cfg.Contexts[*flags.Context].AuthInfo != account {
		return fmt.Errorf("choose one account: got %s and the context %s of %s", account, *flags.Context, cfg.Contexts[*flags.Context].AuthInfo)
	}
	if *flags.Context == "" {
		*flags.Context = name
	}
	*flags.AuthInfoName = ""
	return nil
}

// tenantAccessError explains a tenant the account cannot read when another
// of the person's accounts has it.
func tenantAccessError(cfg *clientcmdapi.Config, account, tenant string, err error) error {
	if apierrors.IsForbidden(err) || apierrors.IsNotFound(err) {
		if other := otherAccountWith(cfg, account, tenant); other != "" {
			return fmt.Errorf("tenant %s is in your account %s, not %s: add `--account %s`", tenant, other, account, other)
		}
	}
	return err
}

// CheckProject verifies the effective namespace before a project-scoped operation.
func (s *Selection) CheckProject(ctx context.Context, flags *genericclioptions.ConfigFlags) error {
	if s.Tenant == "" {
		// An account without a tenant, such as a platform admin's, names
		// one for each command that works in a project.
		if *flags.Namespace != "" {
			return nil
		}
		cfg, err := flags.ToRawKubeConfigLoader().RawConfig()
		if err != nil {
			return err
		}
		if c := cfg.Contexts[selectedContext(&cfg, flags)]; c != nil && c.Namespace != "" {
			return nil
		}
		return errors.New("no tenant selected: choose one with `--tenant NAME` or `airo tenant NAME`")
	}
	if s.project == "" {
		return fmt.Errorf("tenant %s has no project selected: choose one with `airo project`", s.Tenant)
	}
	c, err := selectionClient(flags)
	if err != nil {
		return err
	}
	return requireProject(ctx, c, s.Tenant, s.project)
}

func selectionClient(flags *genericclioptions.ConfigFlags) (dynamic.Interface, error) {
	rc, err := flags.ToRESTConfig()
	if err != nil {
		return nil, err
	}
	return dynamic.NewForConfig(rc)
}

// selectTenant verifies the tenant and project before saving either. A missing
// remembered project leaves tenant-level operations available.
func selectTenant(ctx context.Context, cfg *clientcmdapi.Config, source *clientcmdapi.Context, tenant, project string, rc *rest.Config) error {
	c, err := dynamic.NewForConfig(rc)
	if err != nil {
		return err
	}
	if err := checkTenant(ctx, c, tenant); err != nil {
		return tenantAccessError(cfg, source.AuthInfo, tenant, err)
	}
	name, _, err := contextFor(cfg, source, tenant)
	if err != nil {
		return err
	}
	kctx := cfg.Contexts[name]
	if project != "" {
		if err := requireProject(ctx, c, tenant, project); err != nil {
			return err
		}
		kctx.Namespace = project
	} else {
		kctx.Namespace, err = firstProject(ctx, c, tenant, kctx.Namespace)
		if err != nil {
			return err
		}
	}
	makeCurrent(cfg, name)
	return nil
}

// firstProject returns the project when it is the tenant's and readable,
// else none.
func firstProject(ctx context.Context, c dynamic.Interface, tenant, project string) (string, error) {
	ok, err := hasProject(ctx, c, tenant, project)
	if err != nil && !apierrors.IsForbidden(err) {
		return "", err
	}
	if !ok {
		return "", nil
	}
	return project, nil
}

// configEdit keeps the original snapshot for client-go's locked diff/write.
// A switch or browser login must not undo an unrelated edit from another terminal.
type configEdit struct {
	clientcmd.ConfigAccess
	original *clientcmdapi.Config
}

func (e configEdit) GetStartingConfig() (*clientcmdapi.Config, error) { return e.original, nil }

func (e configEdit) save(cfg *clientcmdapi.Config) error {
	return clientcmd.ModifyConfig(e, *cfg, true)
}
