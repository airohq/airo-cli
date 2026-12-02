// Package trigger implements airo trigger: Triggers that send a
// Connection's events, such as mentions in Slack, to an agent in the
// project.
package trigger

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/spf13/cobra"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/cli-runtime/pkg/genericclioptions"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/airohq/airo-cli/internal/agent"
	"github.com/airohq/airo-cli/internal/await"
	"github.com/airohq/airo-cli/internal/choice"
	"github.com/airohq/airo-cli/internal/connection"
	"github.com/airohq/airo-cli/internal/dryrun"
	"github.com/airohq/airo-cli/internal/generic"
	"github.com/airohq/airo-cli/internal/ui"
	"github.com/airohq/airo-cli/internal/wizard"
)

// The kind behind airo trigger, named only here. The CLI reads it as
// unstructured and uses only the fields it needs (trigger-operator API
// v1alpha1).
var triggerGVK = schema.GroupVersionKind{Group: "triggers.airohq.dev", Version: "v1alpha1", Kind: "Trigger"}

const resource = "triggers.triggers.airohq.dev"

// What --wait knows of a Trigger's Ready reasons (trigger-operator API
// v1alpha1). A refused Trigger needs a change; a blocked one waits for its
// Connection or Agent, which a person makes or installs.
var triggerKind = await.Kind{
	Noun:    "trigger",
	Refused: []string{"InvalidExpression", "InvalidReplyMode", "ConnectionOtherTenant"},
	Blocked: []string{"ConnectionNotFound", "ConnectionNotReady", "AgentNotFound"},
}

// replyNone sends no replies, whatever the connector.
const replyNone = "none"

// The Tenant capabilities the trigger commands need, in the order the
// feature builds on them (DESIGN.md#capabilities-and-solutions).
var needsTriggers = ui.Requirements{Capabilities: []string{"agents", "connections", "triggers"}}

// custom is the name of the events a --filter of the person's own takes.
const custom = "custom"

func names(ps []connection.Preset) []string {
	var n []string
	for _, p := range ps {
		n = append(n, p.Name)
	}
	return n
}

// about is a preset's description as part of a sentence.
func about(p connection.Preset) string {
	d := p.Description
	if d == "" {
		return p.Name
	}
	// Keep a name's capital, as in CloudEvents.
	if r := []rune(d); len(r) > 1 && unicode.IsUpper(r[0]) && !unicode.IsUpper(r[1]) {
		r[0] = unicode.ToLower(r[0])
		d = string(r)
	}
	return d
}

// NewCommand returns the trigger resource commands. tenant returns the
// selected tenant, whose Connections a Trigger may use.
func NewCommand(flags *genericclioptions.ConfigFlags, tenant func() string) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "trigger",
		Aliases: []string{"triggers"},
		Short:   "Manage triggers that send a connection's events to an agent",
		Long:    "Create, list, inspect, edit or delete Triggers in the current project. A Trigger sends the events of one of the tenant's Connections, such as mentions in Slack, to an agent, and the agent's answers go back where the event came from.",
		Example: `  airo trigger create
  airo trigger create --connection acme-slack --agent assistant --on mention,thread,dm
  airo trigger list
  airo trigger describe assistant-slack-mention`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	create := newCreateCommand(flags, tenant)
	ui.Require(needsTriggers, cmd, create)
	generic.Own(cmd, triggerGVK.GroupKind())
	generic.AddBasic(cmd, generic.Commands(flags, resource)...)
	ui.AddCommandGroup(cmd, "trigger", "Trigger Commands", create)
	return cmd
}

// options are the flags of trigger create.
type options struct {
	connection, agent string
	on                []string
	filter, message   string
	reply             string
	wait              *await.Options
}

func newCreateCommand(flags *genericclioptions.ConfigFlags, tenant func() string) *cobra.Command {
	var o options
	var dry *dryrun.Options
	cmd := &cobra.Command{
		Use:   "create [NAME]",
		Short: "Send a connection's events, such as Slack mentions, to an agent",
		Long: `Create makes Triggers that send events of one of the tenant's Connections
to an agent in the project.

On a terminal, airo asks for what the flags leave out: the connection, the
agent, which events, where replies go, and the name.

--on chooses the events from the presets of the connection's connector, one
Trigger for each. Slack's are mention (mentions in channels), thread (the
rest of a thread after a mention: it joins the mention's session and starts
none), dm (direct messages) and all; airo connector describe NAME lists a
connector's. With one preset the Trigger is named NAME; with several,
NAME-<preset>, such as assistant-slack-mention. NAME defaults to
<agent>-<connection without the tenant>.

--filter takes a CEL expression instead, for one Trigger, and --message
the text the agent gets. Other fields of a Trigger go in a file, for
airo apply -f.

In scripts, give --on or --filter: airo takes no events you did not
choose. --connection then defaults to the tenant's only connection, and
--agent to the project's only agent or its default.

The wizard then waits until the Triggers are ready, and a script with
--wait. Otherwise the command ends when the cluster has them: airo trigger
list shows whether each is ready, and airo trigger describe NAME why not.`,
		Example: `  airo trigger create
  airo trigger create --connection acme-slack --agent assistant --on mention,thread,dm
  airo trigger create helper --connection acme-slack --agent helper --on mention --reply channel
  airo trigger create ci --connection acme-ci --agent fixer --filter 'event.type == "build.failed"'`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			t := tenant()
			if t == "" {
				return errors.New("no tenant selected: choose one with `--tenant NAME` or `airo tenant NAME`")
			}
			if o.message != "" && o.filter == "" {
				return errors.New("`--message` goes with `--filter`: the presets of `--on` have their own messages")
			}
			ns, _, err := flags.ToRawKubeConfigLoader().Namespace()
			if err != nil {
				return err
			}
			w := wizard.New(cmd, "trigger", ns)
			if w == nil && len(o.on) == 0 && o.filter == "" {
				return errors.New("choose the events with `--on PRESET`, such as `--on mention` for Slack, or `--filter CEL`: `airo connector describe NAME` lists a connector's presets")
			}
			name := ""
			if len(args) == 1 {
				if name = args[0]; strings.TrimSpace(name) == "" {
					return errors.New("NAME cannot be empty")
				}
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
			return create(ctx, cmd.OutOrStdout(), dry.Client(c), w, t, ns, name, o)
		},
	}
	cmd.Flags().StringVar(&o.connection, "connection", "", "the tenant's Connection whose events to take (default: the tenant's only one)")
	cmd.Flags().StringVar(&o.agent, "agent", "", "the agent to send them to (default: the project's only one, or its default)")
	cmd.Flags().StringSliceVar(&o.on, "on", nil, "the connector's presets of events, one Trigger for each, such as mention,thread,dm for Slack (required in scripts, or --filter)")
	cmd.Flags().StringVar(&o.filter, "filter", "", "a CEL expression on event that chooses the events, for one Trigger")
	cmd.Flags().StringVar(&o.message, "message", "", "with --filter, a CEL expression for the text the agent gets (default: the event as JSON)")
	cmd.Flags().StringVar(&o.reply, "reply", "", "where the agent's answers go: one of the connection's reply modes, such as thread or channel, or none (default: the connection's default)")
	cmd.MarkFlagsMutuallyExclusive("on", "filter")
	generic.CompleteFlag(cmd, "connection", connection.Complete(flags, tenant))
	generic.CompleteFlag(cmd, "agent", agent.CompleteAgents(flags))
	generic.CompleteFlag(cmd, "on", connection.CompletePresets(flags))
	dry = dryrun.AddFlags(cmd)
	o.wait = await.AddFlags(cmd)
	return cmd
}

// create asks for what the flags leave out, creates the Triggers, and says
// whether they are ready.
func create(ctx context.Context, out io.Writer, c client.Client, w *wizard.Wizard, tenant, ns, name string, o options) error {
	var pick choice.Pick
	if w != nil {
		pick = w.Pick
	}
	conn, err := connection.Choose(ctx, c, tenant, o.connection, pick)
	if err != nil {
		return err
	}
	agentName, err := agent.ChooseAgent(ctx, c, ns, o.agent, pick)
	if err != nil {
		return err
	}
	var offered []connection.Preset
	if o.filter == "" {
		connector, err := connection.ConnectorOf(ctx, c, tenant, conn)
		if err != nil {
			return err
		}
		offered = connector.Presets
	}
	kinds, err := chooseEvents(w, conn, offered, o)
	if err != nil {
		return err
	}
	reply, err := chooseReply(w, conn, o.reply)
	if err != nil {
		return err
	}
	if name == "" {
		name = agentName + "-" + strings.TrimPrefix(conn.Name, tenant+"-")
		if w != nil {
			if len(kinds) > 1 {
				w.Note("Each Trigger is named NAME-<preset>, such as " + name + "-" + kinds[0].Name + ".")
			}
			if name, err = w.Suggested("Name", name); err != nil {
				return err
			}
		}
	}

	triggers := make([]*unstructured.Unstructured, len(kinds))
	for i, k := range kinds {
		n := name
		if len(kinds) > 1 {
			n = name + "-" + k.Name
		}
		triggers[i] = build(ns, n, conn.Name, agentName, reply, k)
	}
	var created []*unstructured.Unstructured
	for _, t := range triggers {
		if err := c.Create(ctx, t); err != nil {
			cleanup(c, created)
			if apierrors.IsAlreadyExists(err) {
				return fmt.Errorf("trigger %s/%s exists: pick another name, or delete it with `airo trigger delete %s`", ns, t.GetName(), t.GetName())
			}
			return needsTriggers.Explain(ns, "triggers", fmt.Errorf("create trigger %s/%s: %w", ns, t.GetName(), err))
		}
		created = append(created, t)
	}
	if done, err := dryrun.Finish(c); done {
		return err
	}
	for i, t := range triggers {
		fmt.Fprintf(out, "Created trigger %s/%s: %s\n", ns, t.GetName(), about(kinds[i]))
	}
	fmt.Fprintf(out, "  connection: %s\n", conn.Name)
	fmt.Fprintf(out, "  agent:      %s\n", agentName)
	if reply != "" {
		fmt.Fprintf(out, "  reply:      %s\n", reply)
	}
	return o.wait.Wait(ctx, out, c, w, triggerKind, triggers...)
}

// chooseEvents returns the presets to make Triggers for, of those the
// connector offers: the flags', else the wizard's answers, else in a script
// the preferred ones.
func chooseEvents(w *wizard.Wizard, conn connection.Info, offered []connection.Preset, o options) ([]connection.Preset, error) {
	if o.filter != "" {
		return []connection.Preset{{Name: custom, Description: "events that pass the filter", Filter: o.filter, Message: o.message}}, nil
	}
	if len(o.on) > 0 {
		var kinds []connection.Preset
		for _, on := range o.on {
			i := slices.IndexFunc(offered, func(p connection.Preset) bool { return p.Name == on })
			if i < 0 {
				return nil, fmt.Errorf("`--on %s`: connector %s of connection %s offers %s, or use `--filter`", on, conn.Connector, conn.Name, offers(offered))
			}
			kinds = append(kinds, offered[i])
		}
		return kinds, nil
	}
	if w == nil {
		return nil, fmt.Errorf("choose the events with `--on`: connector %s of connection %s offers %s, or use `--filter`", conn.Connector, conn.Name, offers(offered))
	}
	if len(offered) == 0 {
		filter, err := w.Required("Filter, a CEL expression on event")
		if err != nil {
			return nil, err
		}
		return chooseEvents(nil, conn, nil, options{filter: filter})
	}
	rows := make([]wizard.Option, 0, len(offered))
	for _, p := range offered {
		rows = append(rows, wizard.Option{Name: p.Name, Note: p.Description})
	}
	for {
		// Nothing is checked at first: the person chooses each, as --on does.
		chosen, own, err := w.PickMany("Events to send to the agent", rows, "Write a custom filter")
		if err != nil {
			return nil, err
		}
		if !own {
			return chooseEvents(nil, conn, offered, options{on: chosen})
		}
		filter, err := w.Optional("Filter, a CEL expression on event (Enter to choose presets again)")
		if err != nil && !wizard.Canceled(err) {
			return nil, err
		}
		if filter != "" {
			return chooseEvents(nil, conn, nil, options{filter: filter})
		}
	}
}

func offers(ps []connection.Preset) string {
	if len(ps) == 0 {
		return "no presets"
	}
	return strings.Join(names(ps), ", ")
}

// chooseReply returns the reply mode to set, or empty for the connection's
// default.
func chooseReply(w *wizard.Wizard, conn connection.Info, mode string) (string, error) {
	if mode != "" {
		if mode != replyNone && len(conn.ReplyModes) > 0 && !slices.Contains(conn.ReplyModes, mode) {
			return "", fmt.Errorf("`--reply %s`: connection %s replies to %s, or none", mode, conn.Name, strings.Join(conn.ReplyModes, ", "))
		}
		return mode, nil
	}
	if w == nil || len(conn.ReplyModes) < 2 {
		return "", nil
	}
	options := []wizard.Option{{Name: conn.ReplyModes[0], Note: "default"}}
	for _, m := range conn.ReplyModes[1:] {
		options = append(options, wizard.Option{Name: m})
	}
	options = append(options, wizard.Option{Name: replyNone, Note: "the agent answers nowhere"})
	chosen, err := w.PickOption("reply mode", options)
	if err != nil || chosen == conn.ReplyModes[0] {
		return "", err
	}
	return chosen, nil
}

// build returns a new Trigger with only the fields the choices set, so the
// API's defaults decide the rest.
func build(ns, name, conn, agentName, reply string, k connection.Preset) *unstructured.Unstructured {
	t := &unstructured.Unstructured{}
	t.SetGroupVersionKind(triggerGVK)
	t.SetNamespace(ns)
	t.SetName(name)
	spec := map[string]any{
		"connectionRef": map[string]any{"name": conn},
		"target":        map[string]any{"agentRef": map[string]any{"name": agentName}},
	}
	if k.Filter != "" {
		spec["filter"] = k.Filter
	}
	if k.Message != "" {
		spec["message"] = k.Message
	}
	if k.SessionCreate != "" {
		spec["session"] = map[string]any{"create": k.SessionCreate}
	}
	if reply != "" {
		spec["reply"] = map[string]any{"mode": reply}
	}
	t.Object["spec"] = spec
	return t
}

// cleanup deletes the Triggers a command created before it failed.
func cleanup(c client.Client, created []*unstructured.Unstructured) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, t := range created {
		_ = c.Delete(ctx, t)
	}
}
