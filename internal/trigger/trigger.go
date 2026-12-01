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

	"github.com/spf13/cobra"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/cli-runtime/pkg/genericclioptions"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/airohq/airo-cli/internal/agent"
	"github.com/airohq/airo-cli/internal/choice"
	"github.com/airohq/airo-cli/internal/condition"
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

// Reasons of a Trigger's Ready condition that waiting does not change
// (trigger-operator API v1alpha1). The others, such as ConnectionNotReady,
// pass once the Connection or the Agent is ready.
var refusedReasons = []string{"InvalidExpression", "InvalidReplyMode", "ConnectionOtherTenant"}

// replyNone sends no replies, whatever the connector.
const replyNone = "none"

// The Tenant capabilities the trigger commands need, in the order the
// feature builds on them (DESIGN.md#capabilities-and-solutions).
var needsTriggers = ui.Requirements{Capabilities: []string{"agents", "connections", "triggers"}}

// How long create waits for the router to read a new Trigger.
var statusTimeout = 30 * time.Second

// events is a kind of event a Trigger takes, as a person chooses it: the
// filter, message and session of the Trigger it makes.
type events struct {
	// name is what --on takes, and the suffix of the Trigger's name when
	// one command makes several.
	name string
	// question asks for it in the wizard, and about says what it is.
	question, about string
	filter, message string
	// joinOnly: the Trigger only adds events to a session that another
	// Trigger started (session.create: Never).
	joinOnly bool
}

// everyEvent takes all of a Connection's events, as a Trigger without a
// filter does.
var everyEvent = events{name: "all", about: "every event"}

// connectorEvents are the kinds of event the connectors the platform
// documents offer, as connection-operator's DESIGN.md pairs them: a mention
// starts a thread's session, and a second Trigger takes the rest of the
// thread into it. They are known by the connector's name until the
// platform's Connector kind says a connector's type.
var connectorEvents = map[string][]events{
	"slack": {
		{
			name: "mention", question: "Answer mentions in channels?", about: "mentions in channels",
			filter:  `event.type == "app_mention" && event.sender.kind == "human"`,
			message: `event.data.event.text`,
		},
		{
			name: "thread", question: "Follow the rest of a thread after a mention?", about: "the rest of a thread after a mention",
			filter: `event.type == "message" && event.sender.kind == "human" && has(event.data.event.channel_type) && event.data.event.channel_type != "im"`,
			// An empty answer posts nothing, so the agent can stay out of
			// what people say to each other.
			message:  `"A message in the thread. Answer only if it is meant for you, otherwise answer with nothing: " + event.data.event.text`,
			joinOnly: true,
		},
		{
			name: "dm", question: "Answer direct messages?", about: "direct messages",
			filter:  `event.type == "message" && event.sender.kind == "human" && has(event.data.event.channel_type) && event.data.event.channel_type == "im"`,
			message: `event.data.event.text`,
		},
	},
}

// offered returns the kinds of event a connector offers: its own, and
// every event.
func offered(connector string) []events {
	return append(slices.Clone(connectorEvents[connector]), everyEvent)
}

func names(es []events) []string {
	var n []string
	for _, e := range es {
		n = append(n, e.name)
	}
	return n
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
  airo trigger create --connection acme-slack --agent assistant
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

--on chooses the events, one Trigger for each. For Slack: mention (mentions
in channels), thread (the rest of a thread after a mention: it joins the
mention's session and starts none), dm (direct messages), or all. The
default is every kind the connector offers. With one kind the Trigger is
named NAME; with several, NAME-<kind>, such as assistant-slack-mention.
NAME defaults to <agent>-<connection without the tenant>.

--filter takes a CEL expression instead, for one Trigger, and --message
the text the agent gets. Other fields of a Trigger go in a file, for
airo apply -f.

In scripts, a flag left out takes the tenant's only connection, and the
project's only agent or its default.`,
		Example: `  airo trigger create
  airo trigger create --connection acme-slack --agent assistant
  airo trigger create helper --connection acme-slack --agent helper --on mention --reply channel
  airo trigger create ci --connection acme-ci --agent fixer --filter 'event.type == "build.failed"'`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			t := tenant()
			if t == "" {
				return errors.New("no tenant selected: choose one with --tenant NAME or airo tenant NAME")
			}
			if o.message != "" && o.filter == "" {
				return errors.New("--message goes with --filter: the kinds of --on have their own messages")
			}
			ns, _, err := flags.ToRawKubeConfigLoader().Namespace()
			if err != nil {
				return err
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
			return create(ctx, cmd.OutOrStdout(), dry.Client(c), wizard.New(cmd, "trigger", ns), t, ns, name, o)
		},
	}
	cmd.Flags().StringVar(&o.connection, "connection", "", "the tenant's Connection whose events to take (default: the tenant's only one)")
	cmd.Flags().StringVar(&o.agent, "agent", "", "the agent to send them to (default: the project's only one, or its default)")
	cmd.Flags().StringSliceVar(&o.on, "on", nil, "the events, one Trigger for each: mention, thread, dm or all (default: every kind the connector offers)")
	cmd.Flags().StringVar(&o.filter, "filter", "", "a CEL expression on event that chooses the events, for one Trigger")
	cmd.Flags().StringVar(&o.message, "message", "", "with --filter, a CEL expression for the text the agent gets (default: the event as JSON)")
	cmd.Flags().StringVar(&o.reply, "reply", "", "where the agent's answers go: one of the connection's reply modes, such as thread or channel, or none (default: the connection's default)")
	cmd.MarkFlagsMutuallyExclusive("on", "filter")
	generic.CompleteFlag(cmd, "connection", connection.Complete(flags, tenant))
	generic.CompleteFlag(cmd, "agent", agent.CompleteAgents(flags))
	generic.CompleteFlag(cmd, "on", func(prefix string) []string {
		return generic.WithPrefix(names(offered("slack")), prefix)
	})
	dry = dryrun.AddFlags(cmd)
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
	kinds, err := chooseEvents(w, conn, o)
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
				w.Note("Each Trigger is named NAME-<kind>, such as " + name + "-" + kinds[0].name + ".")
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
			n = name + "-" + k.name
		}
		triggers[i] = build(ns, n, conn.Name, agentName, reply, k)
	}
	var created []*unstructured.Unstructured
	for _, t := range triggers {
		if err := c.Create(ctx, t); err != nil {
			cleanup(c, created)
			if apierrors.IsAlreadyExists(err) {
				return fmt.Errorf("trigger %s/%s exists: pick another name, or delete it with airo trigger delete %s", ns, t.GetName(), t.GetName())
			}
			return needsTriggers.Explain(ns, "triggers", fmt.Errorf("create trigger %s/%s: %w", ns, t.GetName(), err))
		}
		created = append(created, t)
	}
	if done, err := dryrun.Finish(c); done {
		return err
	}
	for i, t := range triggers {
		fmt.Fprintf(out, "Created trigger %s/%s: %s\n", ns, t.GetName(), kinds[i].about)
	}
	fmt.Fprintf(out, "  connection: %s\n", conn.Name)
	fmt.Fprintf(out, "  agent:      %s\n", agentName)
	if reply != "" {
		fmt.Fprintf(out, "  reply:      %s\n", reply)
	}
	return waitReady(ctx, out, c, triggers, kinds)
}

// chooseEvents returns the kinds of event to make Triggers for: the
// flags', else the wizard's answers, else in a script every kind the
// connector offers.
func chooseEvents(w *wizard.Wizard, conn connection.Info, o options) ([]events, error) {
	if o.filter != "" {
		return []events{{name: "custom", about: "events that pass the filter", filter: o.filter, message: o.message}}, nil
	}
	own := connectorEvents[conn.Connector]
	if len(o.on) > 0 {
		var kinds []events
		for _, on := range o.on {
			i := slices.IndexFunc(offered(conn.Connector), func(e events) bool { return e.name == on })
			if i < 0 {
				return nil, fmt.Errorf("--on %s: connection %s (connector %s) offers %s, or --filter", on, conn.Name, conn.Connector, strings.Join(names(offered(conn.Connector)), ", "))
			}
			kinds = append(kinds, offered(conn.Connector)[i])
		}
		return kinds, nil
	}
	if w == nil {
		if len(own) == 0 {
			return []events{everyEvent}, nil
		}
		return own, nil
	}
	if len(own) == 0 {
		filter, err := w.Optional("Filter, a CEL expression on event (Enter for every event)")
		if err != nil || filter == "" {
			return []events{everyEvent}, err
		}
		return chooseEvents(nil, conn, options{filter: filter})
	}
	for {
		var kinds []events
		for _, e := range own {
			yes, err := w.Confirm(e.question, true)
			if err != nil {
				return nil, err
			}
			if yes {
				kinds = append(kinds, e)
			}
		}
		if len(kinds) > 0 {
			return kinds, nil
		}
		w.Problem(errors.New("choose at least one kind of event"))
	}
}

// chooseReply returns the reply mode to set, or empty for the connection's
// default.
func chooseReply(w *wizard.Wizard, conn connection.Info, mode string) (string, error) {
	if mode != "" {
		if mode != replyNone && len(conn.ReplyModes) > 0 && !slices.Contains(conn.ReplyModes, mode) {
			return "", fmt.Errorf("--reply %s: connection %s replies to %s, or none", mode, conn.Name, strings.Join(conn.ReplyModes, ", "))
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
	chosen, err := w.PickOption("reply mode", options, "")
	if err != nil || chosen == conn.ReplyModes[0] {
		return "", err
	}
	return chosen, nil
}

// build returns a new Trigger with only the fields the choices set, so the
// API's defaults decide the rest.
func build(ns, name, conn, agentName, reply string, k events) *unstructured.Unstructured {
	t := &unstructured.Unstructured{}
	t.SetGroupVersionKind(triggerGVK)
	t.SetNamespace(ns)
	t.SetName(name)
	spec := map[string]any{
		"connectionRef": map[string]any{"name": conn},
		"target":        map[string]any{"agentRef": map[string]any{"name": agentName}},
	}
	if k.filter != "" {
		spec["filter"] = k.filter
	}
	if k.message != "" {
		spec["message"] = k.message
	}
	if k.joinOnly {
		spec["session"] = map[string]any{"create": "Never"}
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

// waitReady waits until the router has read each Trigger, and shows what
// keeps one from being ready. A Trigger the router refuses, such as one
// whose filter does not compile, fails the command and is deleted with the
// others. One that waits for its Connection or Agent stays: it is ready
// when they are.
func waitReady(ctx context.Context, out io.Writer, c client.Client, triggers []*unstructured.Unstructured, kinds []events) error {
	waiting := map[string]string{}
	for _, t := range triggers {
		var r condition.Ready
		err := condition.Wait(ctx, c, t, statusTimeout, func(t *unstructured.Unstructured) bool {
			r = condition.ReadyOf(t)
			return r.Seen && r.Reason != ""
		})
		switch {
		case ctx.Err() != nil:
			return nil
		case errors.Is(err, context.DeadlineExceeded):
			return fmt.Errorf("trigger %s/%s has no status after %s: the trigger router has not answered; are triggers turned on in the tenant? The triggers stay: check them with airo trigger list", t.GetNamespace(), t.GetName(), statusTimeout)
		case err != nil:
			return err
		case slices.Contains(refusedReasons, r.Reason):
			cleanup(c, triggers)
			return fmt.Errorf("trigger %s/%s cannot run, and airo deleted the triggers it created: %s", t.GetNamespace(), t.GetName(), r.Message)
		case !r.True:
			// The Connection or Agent is not ready: the same for each.
			waiting[r.Reason] = r.Message
		}
	}
	if len(waiting) == 0 {
		fmt.Fprintln(out, "  ready")
	}
	for _, message := range waiting {
		fmt.Fprintf(out, "  waiting:    %s\n", message)
	}
	if slices.ContainsFunc(kinds, func(e events) bool { return e.name == "mention" }) {
		fmt.Fprintln(out, "Invite the app to a channel, such as with /invite @Airo in Slack, then mention it.")
	}
	return nil
}
