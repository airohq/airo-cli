// Package mcp implements airo mcp: MCPs that say which tools of a tenant's
// Connection may be used from a project, and installing one into the agent
// on the person's machine, which then calls the tools as that person.
package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/cli-runtime/pkg/genericclioptions"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/airohq/airo-cli/internal/await"
	"github.com/airohq/airo-cli/internal/choice"
	"github.com/airohq/airo-cli/internal/condition"
	"github.com/airohq/airo-cli/internal/connection"
	"github.com/airohq/airo-cli/internal/dryrun"
	"github.com/airohq/airo-cli/internal/generic"
	"github.com/airohq/airo-cli/internal/login"
	"github.com/airohq/airo-cli/internal/myaccount"
	"github.com/airohq/airo-cli/internal/ui"
	"github.com/airohq/airo-cli/internal/wizard"
)

// The kind behind airo mcp, named only here. The CLI reads it as
// unstructured and uses only the fields it needs (MCP API v1alpha1).
var mcpGVK = schema.GroupVersionKind{Group: "mcp.airohq.dev", Version: "v1alpha1", Kind: "MCP"}

const resource = "mcps.mcp.airohq.dev"

// tokenScope is the scope of the access token an MCP's address takes.
const tokenScope = "mcp"

// headersTimeout bounds airo mcp headers. The agent gives the helper ten
// seconds, and an error it can show is better than being killed.
const headersTimeout = 8 * time.Second

// The Tenant capabilities the mcp commands need, in the order the feature
// builds on them (DESIGN.md#capabilities-and-solutions).
var needsMCP = ui.Requirements{Capabilities: []string{"agents", "connections", "mcp"}}

// What --wait knows of an MCP: it has no reasons of its own that waiting
// does not change.
var mcpKind = await.Kind{Noun: "mcp"}

// NewCommand returns the mcp resource commands. tenant returns the selected
// tenant, whose Connections an MCP may use.
func NewCommand(flags *genericclioptions.ConfigFlags, tenant func() string) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "mcp",
		Aliases: []string{"mcps"},
		Short:   "Manage MCPs: a connection's tools for the agent on your machine",
		Long: `Create, list, inspect, edit or delete MCPs in the current project, and
install one into ` + agentName + ` on this machine. An MCP says which tools of one of
the tenant's Connections may be used, such as reading GitHub issues. The
agent on your machine calls them as you: you link your own account at the
service once, and the service sees you.`,
		Example: `  airo mcp create github-issues --connection acme-github --tools list_issues,issue_read
  airo mcp list
  airo mcp install github-issues
  airo mcp uninstall github-issues`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	create := newCreateCommand(flags, tenant)
	install, uninstall := newInstallCommand(flags), newUninstallCommand(flags)
	signIn, signOut := newLoginCommand(flags), newLogoutCommand(flags)
	// uninstall changes this machine only, so it names no capability.
	ui.Require(needsMCP, cmd, create, install, signIn, signOut)
	generic.Own(cmd, mcpGVK.GroupKind())
	basic := generic.ReadCommands(flags, resource)
	ownList(basic[0], flags)
	basic = append(basic, generic.NewEditCommand(flags, resource), generic.NewDeleteCommand(flags, resource, afterDelete(flags)))
	generic.AddBasic(cmd, basic...)
	ui.AddCommandGroup(cmd, "mcp", "MCP Commands", create)
	ui.AddCommandGroup(cmd, "local", "Local Agent Commands", install, uninstall, signIn, signOut)
	cmd.AddCommand(newHeadersCommand(flags))
	return cmd
}

// info is what the commands read of an MCP.
type info struct {
	name, connection string
	tools            []string
	// url is the address the agent connects to, audience what the access
	// token must be for, and provider the identity provider's name for
	// the service, under which a person links their account.
	url, audience, provider string
	ready                   condition.Ready
	// resources are the resources of the account the MCP is limited to.
	// None means the whole account.
	resources []string
	// people and agents say who can use the MCP (status.callers). A
	// cluster from before the field says nothing, and both are then true:
	// its MCPs served both.
	people, agents bool
}

// usable reports whether a person's agent can connect: people can use the
// MCP, it has an address and its Ready condition is True.
func (i info) usable() bool { return i.people && i.url != "" && i.ready.True }

// callers names who can use the MCP, for a list.
func (i info) callers() string {
	switch {
	case i.people && i.agents:
		return "both"
	case i.people:
		return "people"
	case i.agents:
		return "agents"
	}
	return "nobody"
}

// notFor says why a caller cannot use the MCP: the people who install it
// or the project's agents. It is empty for a caller that can.
func (i info) notFor(agents bool) string {
	switch {
	case agents && i.agents, !agents && i.people:
		return ""
	case !i.people && !i.agents:
		return "nobody can use it: see why with `airo mcp describe " + i.name + "`"
	case agents && len(i.resources) > 0:
		return "it is limited to resources, and its connector can limit only people to them"
	case agents:
		return "its service takes only a person's own account, so only people can use it"
	case len(i.resources) > 0:
		return "it is limited to resources, and its connector can limit only the project's agents to them"
	}
	return "its connector does not let people call the service as themselves, so only the project's agents can use it"
}

func infoOf(obj *unstructured.Unstructured) info {
	i := info{name: obj.GetName(), ready: condition.ReadyOf(obj), people: true, agents: true}
	if callers, found, _ := unstructured.NestedMap(obj.Object, "status", "callers"); found {
		i.people, _ = callers["people"].(bool)
		i.agents, _ = callers["agents"].(bool)
	}
	i.resources, _, _ = unstructured.NestedStringSlice(obj.Object, "spec", "resources")
	for n, r := range i.resources {
		i.resources[n] = ui.Text(r)
	}
	i.connection = textAt(obj, "spec", "connection")
	i.tools, _, _ = unstructured.NestedStringSlice(obj.Object, "spec", "tools")
	i.url = textAt(obj, "status", "url")
	i.audience = textAt(obj, "status", "audience")
	i.provider = textAt(obj, "status", "credentialProvider")
	return i
}

// textAt returns the string field at path, without terminal controls.
func textAt(obj *unstructured.Unstructured, path ...string) string {
	s, _, _ := unstructured.NestedString(obj.Object, path...)
	return ui.Text(s)
}

// accounts is the person's linked accounts at the identity provider.
// myaccount.Client is the one outside tests.
type accounts interface {
	Accounts(ctx context.Context) ([]myaccount.Account, error)
	Link(ctx context.Context, out io.Writer, connection string) error
	Remove(ctx context.Context, id string) error
}

// session is what a command works with: the project in the cluster, the
// person's sign-in, and the agent on this machine.
type session struct {
	c client.Client
	// context is the kubeconfig context of the account and tenant, and
	// ns the project.
	context, ns string
	// kubeconfig is --kubeconfig as an absolute path, or empty.
	kubeconfig string
	// accounts is nil when the account does not sign in through the
	// platform, and accountsErr says why.
	accounts    accounts
	accountsErr error
	agent       localAgent
	out, errOut io.Writer
}

func newSession(cmd *cobra.Command, flags *genericclioptions.ConfigFlags, c client.Client) (*session, error) {
	loader := flags.ToRawKubeConfigLoader()
	ns, _, err := loader.Namespace()
	if err != nil {
		return nil, err
	}
	cfg, err := loader.ConfigAccess().GetStartingConfig()
	if err != nil {
		return nil, err
	}
	s := &session{c: c, ns: ns, context: *flags.Context, agent: newAgent(), out: cmd.OutOrStdout(), errOut: cmd.ErrOrStderr()}
	if s.context == "" {
		s.context = cfg.CurrentContext
	}
	if flags.KubeConfig != nil && *flags.KubeConfig != "" {
		if s.kubeconfig, err = filepath.Abs(*flags.KubeConfig); err != nil {
			return nil, err
		}
	}
	signIn, err := login.SignInOf(cfg, s.context)
	if err != nil {
		s.accountsErr = fmt.Errorf("linking an account needs a sign-in with `airo login`: %w", err)
		return s, nil
	}
	audience := myaccount.Audience(signIn.Issuer())
	s.accounts = myaccount.New(signIn.Issuer(), func(ctx context.Context) (string, error) {
		return signIn.AccessToken(ctx, audience, myaccount.Scopes)
	})
	return s, nil
}

// run builds the session of a command that takes an MCP's name, and runs
// it until it ends or the person stops it.
func run(flags *genericclioptions.ConfigFlags, do func(context.Context, *session, string) error) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		cfg, err := flags.ToRESTConfig()
		if err != nil {
			return err
		}
		c, err := client.New(cfg, client.Options{})
		if err != nil {
			return err
		}
		s, err := newSession(cmd, flags, c)
		if err != nil {
			return err
		}
		ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return do(ctx, s, args[0])
	}
}

// get reads the MCP name of the project.
func (s *session) get(ctx context.Context, name string) (info, error) {
	return get(ctx, s.c, s.ns, name)
}

// linked returns the person's linked accounts at the service provider
// names.
func (s *session) linked(ctx context.Context, provider string) ([]myaccount.Account, error) {
	if s.accounts == nil {
		return nil, s.accountsErr
	}
	all, err := s.accounts.Accounts(ctx)
	if err != nil {
		return nil, fmt.Errorf("read your linked accounts: %w", err)
	}
	var found []myaccount.Account
	for _, a := range all {
		if a.Connection == provider {
			found = append(found, a)
		}
	}
	return found, nil
}

// options are the flags of mcp create.
type options struct {
	connection string
	tools      []string
	// toolsGiven says --tools was given, so the wizard does not ask.
	toolsGiven bool
	// resources are the resources of the account to limit the MCP to, and
	// resourcesGiven says --resources was given.
	resources      []string
	resourcesGiven bool
	wait           *await.Options
}

func newCreateCommand(flags *genericclioptions.ConfigFlags, tenant func() string) *cobra.Command {
	var o options
	var dry *dryrun.Options
	cmd := &cobra.Command{
		Use:   "create [NAME]",
		Short: "Allow tools of a connection in the project",
		Long: `Create makes an MCP in the project: the tools of one of the tenant's
Connections that may be used from it.

--tools names the tools, and without it every tool of the service is
allowed. Two MCPs on one Connection give two sets of tools, such as one
that reads and one that writes.

--resources limits the MCP to some of the account's resources, such as two
GitHub repositories. The service itself then refuses the rest, whatever
tool is called. The connector says who it can limit: for GitHub only the
project's agents, so airo mcp install refuses such an MCP there. A
connector that can limit nobody refuses --resources.

On a terminal, airo asks for what is left out: the name, the connection,
the tools and, where the connector can limit them, the resources. A
Connection lists the tools its app has at the service,
and airo shows them as a checklist. A person who installs the MCP may have
other tools, so the checklist also takes names you write, and --tools takes
any name. In scripts, give NAME, and --connection defaults to the tenant's
only connection.

The wizard then waits until the MCP is ready, and a script with --wait.
Otherwise the command ends when the cluster has it: airo mcp list shows
whether it is ready, and airo mcp describe NAME why not.`,
		Example: `  airo mcp create github-issues --connection acme-github --tools list_issues,issue_read
  airo mcp create github --connection acme-github    # every tool
  airo mcp create shop --connection acme-github --resources shop,web   # two repositories`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			t := tenant()
			if t == "" {
				return errors.New("no tenant selected: choose one with `--tenant NAME` or `airo tenant NAME`")
			}
			ns, _, err := flags.ToRawKubeConfigLoader().Namespace()
			if err != nil {
				return err
			}
			w := wizard.New(cmd, "mcp", ns)
			name, err := w.Name(args)
			if err != nil {
				return err
			}
			cfg, err := flags.ToRESTConfig()
			if err != nil {
				return err
			}
			c, err := client.New(cfg, client.Options{})
			if err != nil {
				return err
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			o.toolsGiven = cmd.Flags().Changed("tools")
			o.resourcesGiven = cmd.Flags().Changed("resources")
			return create(ctx, cmd.OutOrStdout(), dry.Client(c), w, t, ns, name, o)
		},
	}
	cmd.Flags().StringVar(&o.connection, "connection", "", "the tenant's Connection whose tools to allow (default: the tenant's only one)")
	cmd.Flags().StringSliceVar(&o.tools, "tools", nil, "the tools to allow, such as list_issues,issue_read (default: every tool)")
	cmd.Flags().StringSliceVar(&o.resources, "resources", nil, "the resources of the account to limit the MCP to, such as the repositories shop,web. The connector says who can use such an MCP (default: thewhole account)")
	generic.CompleteFlag(cmd, "connection", connection.Complete(flags, tenant))
	dry = dryrun.AddFlags(cmd)
	o.wait = await.AddFlags(cmd)
	return cmd
}

// create asks for the connection the flags leave out, creates the MCP, and
// says how to install it.
func create(ctx context.Context, out io.Writer, c client.Client, w *wizard.Wizard, tenant, ns, name string, o options) error {
	var conn connection.Info
	if o.connection == "" {
		var pick choice.Pick
		if w != nil {
			pick = w.Pick
		}
		var err error
		if conn, err = connection.Choose(ctx, c, tenant, "", pick); err != nil {
			return err
		}
		o.connection = conn.Name
	} else {
		// A named connection is the person's: the cluster says in the
		// MCP's status whether it exists, and the MCP works once it does.
		// It is read only for its list of tools.
		conn, _ = connection.Find(ctx, c, o.connection)
	}
	tools := toolNames(o.tools)
	if w != nil && !o.toolsGiven {
		var err error
		if tools, err = askTools(w, conn); err != nil {
			return err
		}
	}
	// The connector says whether an MCP on it can be limited. A cluster
	// that does not show it decides by itself, in the MCP's status.
	access := connection.MCPAccessOf(ctx, c, conn.Connector)
	scoping := access.People.Uses(true) || access.Agents.Uses(true)
	resources := toolNames(o.resources)
	switch {
	case len(resources) > 0 && access.Known && !scoping:
		return fmt.Errorf("connection %s cannot limit an MCP to resources: its connector %s does not support it. Leave `--resources` out", o.connection, conn.Connector)
	case w != nil && !o.resourcesGiven && scoping:
		// The connector limits one caller or both, and says which.
		switch {
		case !access.People.Uses(true):
			w.Note("An MCP limited to resources is for the project's agents only on this connection.")
		case !access.Agents.Uses(true):
			w.Note("An MCP limited to resources is for people only on this connection.")
		}
		answer, err := w.Optional("Resources to limit the MCP to, separated by commas")
		if err != nil {
			return err
		}
		resources = toolNames(strings.Split(answer, ","))
	}
	obj := build(ns, name, o.connection, tools, resources)
	if err := c.Create(ctx, obj); err != nil {
		switch {
		case apierrors.IsAlreadyExists(err):
			return fmt.Errorf("mcp %s/%s exists: pick another name, or delete it with `airo mcp delete %s`", ns, name, name)
		case meta.IsNoMatchError(err):
			return notServed()
		}
		return needsMCP.Explain(ns, "MCPs", fmt.Errorf("create mcp %s/%s: %w", ns, name, err))
	}
	if done, err := dryrun.Finish(c); done {
		return err
	}
	fmt.Fprintf(out, "Created mcp %s/%s\n", ns, name)
	fmt.Fprintf(out, "  connection: %s\n", o.connection)
	fmt.Fprintf(out, "  tools:      %s\n", toolsText(tools, ", "))
	if unlisted := unlistedTools(conn, tools); len(unlisted) > 0 {
		styles := ui.NewStyles(out)
		text := fmt.Sprintf("connection %s does not list %s among the tools of its app. A person may still have them: see the list with %s",
			o.connection, strings.Join(unlisted, ", "), ui.Code("airo connection get "+o.connection+" -o yaml"))
		fmt.Fprintln(out, "  "+styles.NeedsAttention(styles.Message(text)))
	}
	if len(resources) > 0 {
		fmt.Fprintf(out, "  resources:  %s\n", strings.Join(resources, ", "))
	}
	if err := o.wait.Wait(ctx, out, c, w, mcpKind, obj); err != nil {
		return err
	}
	// Who can use it decides what comes next, and the connector says who.
	people, agents := access.People.Uses(len(resources) > 0), access.Agents.Uses(len(resources) > 0)
	switch {
	case !access.Known && len(resources) > 0, access.Known && !people && !agents:
		// The cluster decides, in the MCP's status.
		ui.Next(out, "See who can use it with:", "airo mcp list")
	case access.Known && !people:
		ui.Next(out, "Only the project's agents can use it. Give it to one with:", "airo agent mcp add "+name+" --agent AGENT")
	case access.Known && !agents:
		ui.Next(out, "Only people can use it, not the project's agents. Install it into "+agentName+" on this machine with:", "airo mcp install "+name)
	default:
		ui.Next(out, "Install it into "+agentName+" on this machine with:", "airo mcp install "+name)
	}
	return nil
}

// build returns a new MCP with only the fields the flags set.
func build(ns, name, conn string, tools, resources []string) *unstructured.Unstructured {
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(mcpGVK)
	obj.SetNamespace(ns)
	obj.SetName(name)
	spec := map[string]any{"connection": conn}
	if len(tools) > 0 {
		list := make([]any, len(tools))
		for i, t := range tools {
			list[i] = t
		}
		spec["tools"] = list
	}
	if len(resources) > 0 {
		list := make([]any, len(resources))
		for i, r := range resources {
			list[i] = r
		}
		spec["resources"] = list
	}
	obj.Object["spec"] = spec
	return obj
}

// toolNames are the names a person gave, each once, without empty ones.
func toolNames(given []string) []string {
	var tools []string
	for _, t := range given {
		if t = strings.TrimSpace(t); t != "" && !slices.Contains(tools, t) {
			tools = append(tools, t)
		}
	}
	return tools
}

// writeTools is the checklist's last row. The Connection lists what its
// app sees, and a person may have a tool the list lacks.
const writeTools = "Write the names"

// askTools asks which tools the MCP allows, and returns none for every
// tool. A Connection that lists its tools gets a checklist of them. Any
// other gets a question for the names, where an empty answer is every tool.
func askTools(w *wizard.Wizard, conn connection.Info) ([]string, error) {
	const write = "Tools to allow, separated by commas"
	if !conn.ToolsListed || len(conn.Tools) == 0 {
		answer, err := w.Optional(write + " (empty for every tool)")
		return toolNames(strings.Split(answer, ",")), err
	}
	// Every tool is what an MCP without --tools allows, so it is the
	// answer Enter keeps.
	every, err := w.Confirm(fmt.Sprintf("Allow every tool of %s, which lists %d?", conn.Name, len(conn.Tools)), true)
	if err != nil || every {
		return nil, err
	}
	rows := make([]wizard.Option, 0, len(conn.Tools))
	for _, t := range conn.Tools {
		rows = append(rows, wizard.Option{Name: t.Name, Note: t.Description})
	}
	names, other, err := w.PickMany("Tools the MCP allows", rows, writeTools)
	if err != nil {
		return nil, err
	}
	if !other {
		return names, nil
	}
	for {
		answer, err := w.Required(write)
		if err != nil {
			return nil, err
		}
		if tools := toolNames(strings.Split(answer, ",")); len(tools) > 0 {
			return tools, nil
		}
	}
}

// unlistedTools are the tools that the Connection's list lacks. A
// Connection without a list says nothing about any tool.
func unlistedTools(conn connection.Info, tools []string) []string {
	if !conn.ToolsListed || len(conn.Tools) == 0 {
		return nil
	}
	var unlisted []string
	for _, t := range tools {
		if !slices.ContainsFunc(conn.Tools, func(l connection.Tool) bool { return l.Name == t }) {
			unlisted = append(unlisted, t)
		}
	}
	return unlisted
}

// toolsText names the allowed tools, or all for an MCP that names none.
func toolsText(tools []string, sep string) string {
	if len(tools) == 0 {
		return "all"
	}
	return strings.Join(tools, sep)
}

// ownList makes list print airo's table, which adds what only this machine
// and the identity provider know. A flag of the list's own, such as -o yaml
// or -A, asks for the cluster's objects as kubectl prints them instead.
func ownList(list *cobra.Command, flags *genericclioptions.ConfigFlags) {
	server := list.RunE
	list.Long = `List the project's MCPs.

CALLERS says who can use an MCP: people, who install it into the agent on
their machine, the project's agents, both or nobody. The MCP's connector
decides it: a service that takes only a person's own account serves people
only, and an MCP limited to resources serves whom the connector can limit.

READY says whether its callers can connect. ACCOUNT says whether your own
account at the MCP's service is linked: airo mcp login NAME links it.
INSTALLED says whether airo added the MCP to ` + agentName + ` on this machine.

A flag such as -o yaml or -A prints the cluster's objects instead.`
	list.RunE = func(cmd *cobra.Command, args []string) error {
		own := true
		cmd.LocalNonPersistentFlags().VisitAll(func(f *pflag.Flag) { own = own && !f.Changed })
		if !own {
			return server(cmd, args)
		}
		return run(flags, func(ctx context.Context, s *session, _ string) error { return printList(ctx, s) })(cmd, []string{""})
	}
}

// printList prints the project's MCPs.
func printList(ctx context.Context, s *session) error {
	items, err := list(ctx, s.c, s.ns)
	if err != nil {
		return err
	}
	if len(items) == 0 {
		fmt.Fprintf(s.errOut, "No mcps found in project %s.\n", s.ns)
		return nil
	}
	// One call tells every MCP's account. A failure leaves them unknown,
	// and the list still shows what the cluster knows.
	var all []myaccount.Account
	known := false
	if s.accounts != nil {
		var err error
		all, err = s.accounts.Accounts(ctx)
		known = err == nil
	}
	// The state is this machine's, and a list works without it.
	st, err := loadState()
	if err != nil {
		st = &state{}
	}
	// The table fits 80 columns, so the resources are left to describe:
	// an MCP with any is for agents, which CALLERS says.
	rows := [][]string{{"NAME", "CONNECTION", "TOOLS", "CALLERS", "READY", "ACCOUNT", "INSTALLED"}}
	for i := range items {
		m := infoOf(&items[i])
		tools := "all"
		if len(m.tools) > 0 {
			tools = strconv.Itoa(len(m.tools))
		}
		// Ready for whoever can use it: people need the address.
		ready := "False"
		if m.usable() || (m.ready.True && m.agents && !m.people) {
			ready = "True"
		}
		account := "unknown"
		if !m.people {
			// Nobody links an account for an MCP people cannot use.
			account = "-"
		} else if known && m.provider != "" {
			account = "not linked"
			for _, a := range all {
				if a.Connection == m.provider {
					account = "linked"
				}
			}
		}
		installed := "no"
		if e := st.find(s.context, s.ns, m.name); e != nil && e.Added {
			installed = "yes"
		}
		rows = append(rows, []string{m.name, m.connection, tools, m.callers(), ready, account, installed})
	}
	return ui.Table(s.out, rows)
}

func newLoginCommand(flags *genericclioptions.ConfigFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "login NAME",
		Short: "Link your account at the MCP's service",
		Long: `Login links your own account at the MCP's service, such as GitHub, to your
sign-in at the platform. The browser opens, and you approve at the service.
The agent on your machine then calls the MCP's tools as you.

The link is once for each person and service: a second MCP of the same
service is already linked. The platform's identity provider keeps your
token for the service. It is not stored on this machine.

The browser returns to ` + myaccount.Redirect + ` on this machine.`,
		Example:           "  airo mcp login github-issues",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: generic.FirstArg(generic.Names(flags, resource, nil)),
		RunE: run(flags, func(ctx context.Context, s *session, name string) error {
			return s.login(ctx, name)
		}),
	}
}

// login links the person's account at the service of the MCP name. An MCP
// that people cannot use needs no account of theirs.
func (s *session) login(ctx context.Context, name string) error {
	m, err := s.get(ctx, name)
	if err != nil {
		return err
	}
	if why := m.notFor(false); why != "" {
		return fmt.Errorf("mcp %s needs no account of yours: %s", name, why)
	}
	already, err := s.link(ctx, m)
	if err != nil {
		return err
	}
	if already {
		fmt.Fprintf(s.out, "Already linked: your %s account.\n", m.provider)
	}
	return nil
}

// link links the person's account at the MCP's service unless it is linked
// already, which it reports.
func (s *session) link(ctx context.Context, m info) (already bool, err error) {
	if m.provider == "" {
		return false, fmt.Errorf("mcp %s does not say which service to link: it is not ready. See why with `airo mcp describe %s`", m.name, m.name)
	}
	found, err := s.linked(ctx, m.provider)
	if err != nil {
		return false, err
	}
	if len(found) > 0 {
		return true, nil
	}
	fmt.Fprintf(s.out, "Linking your %s account for mcp %s.\n", m.provider, m.name)
	if err := s.accounts.Link(ctx, s.out, m.provider); err != nil {
		return false, fmt.Errorf("link your %s account: %w", m.provider, err)
	}
	fmt.Fprintln(s.out, "Linked.")
	return false, nil
}

func newLogoutCommand(flags *genericclioptions.ConfigFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "logout NAME",
		Short: "Remove the link to your account at the MCP's service",
		Long: `Logout removes the link between your sign-in at the platform and your
account at the MCP's service. Every MCP of that service stops working for
you within a few minutes, until you link the account again with
airo mcp login NAME. The MCPs stay installed.`,
		Example:           "  airo mcp logout github-issues",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: generic.FirstArg(generic.Names(flags, resource, nil)),
		RunE: run(flags, func(ctx context.Context, s *session, name string) error {
			return s.unlink(ctx, name)
		}),
	}
}

// unlink removes the person's linked account at the service of the MCP
// name.
func (s *session) unlink(ctx context.Context, name string) error {
	m, err := s.get(ctx, name)
	if err != nil {
		return err
	}
	if m.provider == "" {
		return fmt.Errorf("mcp %s does not say which service it links: it is not ready. See why with `airo mcp describe %s`", name, name)
	}
	found, err := s.linked(ctx, m.provider)
	if err != nil {
		return err
	}
	if len(found) == 0 {
		fmt.Fprintf(s.out, "Not linked: no %s account to remove.\n", m.provider)
		return nil
	}
	for _, a := range found {
		if err := s.accounts.Remove(ctx, a.ID); err != nil {
			return fmt.Errorf("remove the link to your %s account: %w", m.provider, err)
		}
	}
	fmt.Fprintf(s.out, "Removed the link to your %s account.\n", m.provider)
	return nil
}

func newInstallCommand(flags *genericclioptions.ConfigFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "install NAME",
		Short: "Add the MCP to " + agentName + " on this machine",
		Long: `Install adds the MCP to ` + agentName + ` for your user, under the MCP's name, so
every project on this machine can use it. If your account at the MCP's
service is not linked yet, the browser opens first, as with
airo mcp login NAME.

` + agentName + ` gets no token to keep. Each time it connects it runs
airo mcp headers, which gives it your current sign-in, so airo must stay
where it is installed. When the sign-in has ended, run airo login.

The installed MCPs follow the active account and tenant: airo login,
airo account and airo tenant remove the entries airo added for another
one and add those installed for the new one. airo changes only the
entries it added.

Without ` + agentName + ` on this machine, install prints the definition to add
to another agent yourself.`,
		Example:           "  airo mcp install github-issues",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: generic.FirstArg(generic.Names(flags, resource, nil)),
		RunE: run(flags, func(ctx context.Context, s *session, name string) error {
			return s.install(ctx, name)
		}),
	}
}

func (s *session) install(ctx context.Context, name string) error {
	m, err := s.get(ctx, name)
	if err != nil {
		return err
	}
	if why := m.notFor(false); why != "" {
		hint := ""
		if m.agents {
			hint = fmt.Sprintf(". Give it to an agent with `airo agent mcp add %s --agent AGENT`", name)
		}
		return fmt.Errorf("mcp %s cannot be installed: %s%s", name, why, hint)
	}
	if !m.usable() {
		why := m.ready.Message
		if why == "" {
			why = m.ready.Reason
		}
		if why == "" {
			why = "the cluster has not answered yet"
		}
		return fmt.Errorf("mcp %s is not ready: %s. See why with `airo mcp describe %s`", name, ui.Text(why), name)
	}
	// The agent sends the person's token there (DESIGN.md#apis).
	if !strings.HasPrefix(m.url, "https://") {
		return fmt.Errorf("mcp %s has the address %s, which is not https", name, m.url)
	}
	if m.audience == "" {
		return fmt.Errorf("mcp %s does not say what a token for it must be for: this airo may not match the cluster, update it", name)
	}
	if _, err := s.link(ctx, m); err != nil {
		return err
	}
	entry := installed{Context: s.context, Project: s.ns, Name: name, URL: m.url, Audience: m.audience, Kubeconfig: s.kubeconfig}
	def, err := definition(entry)
	if err != nil {
		return err
	}
	if !s.agent.Available() {
		fmt.Fprintf(s.errOut, "%s is not on this machine: no claude on the PATH. Add this MCP server to your agent yourself, as %s:\n", agentName, name)
		fmt.Fprintln(s.out, def)
		return nil
	}
	st, err := loadState()
	if err != nil {
		return err
	}
	// Only an entry airo added is replaced: one of the person's own under
	// the same name makes the add fail, and stays.
	if st.added(name) != nil {
		if err := s.agent.Remove(ctx, name); err != nil {
			return err
		}
	}
	st.remove(func(e installed) bool {
		return e.Name == name && (e.Added || (e.Context == entry.Context && e.Project == entry.Project))
	})
	if err := s.agent.Add(ctx, name, def); err != nil {
		_ = st.save()
		return fmt.Errorf("add %s to %s: %w. airo replaces only what it added: remove an MCP server of your own with `claude mcp remove --scope user %s`", name, agentName, err, name)
	}
	entry.Added = true
	st.Installed = append(st.Installed, entry)
	if err := st.save(); err != nil {
		return fmt.Errorf("added %s to %s, but could not record it in %s: %w", name, agentName, st.path, err)
	}
	fmt.Fprintf(s.out, "Added %q to %s.\n", name, agentName)
	return nil
}

func newUninstallCommand(flags *genericclioptions.ConfigFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "uninstall NAME",
		Short: "Remove the MCP from " + agentName + " on this machine",
		Long: `Uninstall removes the MCP that airo mcp install added to ` + agentName + `.
The MCP stays in the project, and your account at its service stays
linked: airo mcp logout NAME removes the link.`,
		Example:           "  airo mcp uninstall github-issues",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: generic.FirstArg(generic.Names(flags, resource, nil)),
		RunE: func(cmd *cobra.Command, args []string) error {
			// It reads no MCP: the MCP may be gone already.
			s, err := newSession(cmd, flags, nil)
			if err != nil {
				return err
			}
			removed, err := s.uninstall(cmd.Context(), args[0])
			if err == nil && !removed {
				err = fmt.Errorf("airo did not install mcp %s of project %s on this machine", args[0], s.ns)
			}
			return err
		},
	}
}

// uninstall removes the MCP name of the project from the agent and from
// the state, and reports whether airo had installed it.
func (s *session) uninstall(ctx context.Context, name string) (bool, error) {
	st, err := loadState()
	if err != nil {
		return false, err
	}
	e := st.find(s.context, s.ns, name)
	if e == nil {
		return false, nil
	}
	if e.Added {
		if !s.agent.Available() {
			return false, fmt.Errorf("%s is not on this machine: no claude on the PATH to remove %s with", agentName, name)
		}
		if err := s.agent.Remove(ctx, name); err != nil {
			return false, err
		}
		fmt.Fprintf(s.out, "Removed %q from %s.\n", name, agentName)
	} else {
		fmt.Fprintf(s.out, "Removed %q: it was installed for this account and tenant, and %s did not hold it now.\n", name, agentName)
	}
	context, project := s.context, s.ns
	st.remove(func(e installed) bool { return e.Context == context && e.Project == project && e.Name == name })
	return true, st.save()
}

// afterDelete removes a deleted MCP from the agent, when airo installed it.
func afterDelete(flags *genericclioptions.ConfigFlags) func(*cobra.Command, string) error {
	return func(cmd *cobra.Command, name string) error {
		s, err := newSession(cmd, flags, nil)
		if err != nil {
			return err
		}
		_, err = s.uninstall(cmd.Context(), name)
		return err
	}
}

// newHeadersCommand returns the helper the agent runs at each connection.
// People do not run it.
func newHeadersCommand(flags *genericclioptions.ConfigFlags) *cobra.Command {
	var audience string
	cmd := &cobra.Command{
		Use:    "headers",
		Short:  "Print the HTTP headers for an installed MCP (the local agent's headers helper)",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, cancel := context.WithTimeout(cmd.Context(), headersTimeout)
			defer cancel()
			cfg, err := flags.ToRawKubeConfigLoader().ConfigAccess().GetStartingConfig()
			if err != nil {
				return err
			}
			name := *flags.Context
			if name == "" {
				name = cfg.CurrentContext
			}
			signIn, err := login.SignInOf(cfg, name)
			if err != nil {
				return err
			}
			// Never a sign-in or a question: nobody is there to answer.
			token, err := signIn.AccessToken(ctx, audience, tokenScope)
			if err != nil {
				return err
			}
			// stdout is the headers and nothing else.
			return json.NewEncoder(cmd.OutOrStdout()).Encode(map[string]string{"Authorization": "Bearer " + token})
		},
	}
	cmd.Flags().StringVar(&audience, "audience", "", "what the access token must be for: the MCP's status.audience")
	_ = cmd.MarkFlagRequired("audience")
	return cmd
}
