package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/cli-runtime/pkg/genericclioptions"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/airohq/airo-cli/internal/dryrun"
	"github.com/airohq/airo-cli/internal/generic"
	"github.com/airohq/airo-cli/internal/mcp"
	"github.com/airohq/airo-cli/internal/picker"
	"github.com/airohq/airo-cli/internal/ui"
)

// The verbs of airo agent mcp need the agents and what an MCP needs.
var needsAgentMCPs = ui.Requirements{Capabilities: []string{"agents", "connections", "mcp"}}

// usedMCP is the MCP a tools entry of an Agent names, or "" for a tool that
// is no MCP of the project, which the verbs leave as it is.
func usedMCP(entry any) string {
	m, _ := entry.(map[string]any)
	if kind, _, _ := unstructured.NestedString(m, "mcp", "server", "kind"); kind != mcpServerKind {
		return ""
	}
	name, _, _ := unstructured.NestedString(m, "mcp", "server", "name")
	return name
}

// usedMCPs are the MCPs the tools entries name, in the Agent's order.
func usedMCPs(entries []any) []string {
	var names []string
	for _, entry := range entries {
		if name := usedMCP(entry); name != "" {
			names = append(names, name)
		}
	}
	return names
}

// listMCPs prints the MCPs the Agent uses as a table.
func listMCPs(ctx context.Context, out, errOut io.Writer, c client.Client, ns, agent string) error {
	a, err := getAgent(ctx, c, ns, agent)
	if err != nil {
		return err
	}
	entries, err := inlineList(a, "tools")
	if err != nil {
		return err
	}
	used := usedMCPs(entries)
	if len(used) == 0 {
		ui.Next(errOut, fmt.Sprintf("Agent %s uses no MCP. Add one with:", agent), "airo agent mcp add MCP --agent "+agent)
		return nil
	}
	refs, err := mcp.List(ctx, c, ns)
	if err != nil {
		return err
	}
	tw := tabwriter.NewWriter(out, 0, 0, 3, ' ', 0)
	fmt.Fprintln(tw, "NAME\tCONNECTION\tTOOLS\tREADY")
	for _, name := range used {
		i := slices.IndexFunc(refs, func(r mcp.Ref) bool { return r.Name == name })
		if i < 0 {
			// The Agent names a server the project has no MCP for.
			fmt.Fprintf(tw, "%s\t-\t-\tno such mcp\n", name)
			continue
		}
		tools := "all"
		if n := len(refs[i].Tools); n > 0 {
			tools = strconv.Itoa(n)
		}
		ready := "True"
		if !refs[i].Ready {
			ready = "False"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", name, refs[i].Connection, tools, ready)
	}
	return tw.Flush()
}

// errUnchanged ends a change that has nothing to save.
var errUnchanged = errors.New("unchanged")

// addMCP lets the Agent use the project's MCP name. One the project lacks
// is an error, and one the Agent uses already changes nothing.
func addMCP(ctx context.Context, out io.Writer, c client.Client, ns, agent, name string, timeout time.Duration) error {
	ref, err := mcp.Get(ctx, c, ns, name)
	if err != nil {
		return err
	}
	if err := forAgents(ref); err != nil {
		return err
	}
	a, err := changeInline(ctx, c, ns, agent, "tools", func(_ *unstructured.Unstructured, entries []any) ([]any, error) {
		if slices.Contains(usedMCPs(entries), name) {
			return nil, errUnchanged
		}
		return append(entries, mcpEntry(name)), nil
	})
	if errors.Is(err, errUnchanged) {
		fmt.Fprintf(out, "Agent %s/%s uses mcp %s already\n", ns, agent, name)
		return nil
	}
	if err != nil {
		return err
	}
	if done, err := dryrun.Finish(c); done {
		return err
	}
	fmt.Fprintf(out, "Added mcp %s to agent %s/%s\n", name, ns, agent)
	printMCPs(out, []mcp.Ref{ref})
	return finish(ctx, out, c, a, timeout)
}

// removeMCP takes the MCP from the Agent's tools. It reads no MCP, so it
// also removes one the project no longer has.
func removeMCP(ctx context.Context, out io.Writer, c client.Client, ns, agent, name string, timeout time.Duration) error {
	a, err := changeInline(ctx, c, ns, agent, "tools", func(_ *unstructured.Unstructured, entries []any) ([]any, error) {
		i := slices.IndexFunc(entries, func(entry any) bool { return usedMCP(entry) == name })
		if i >= 0 {
			return slices.Delete(entries, i, i+1), nil
		}
		used := usedMCPs(entries)
		if len(used) == 0 {
			return nil, fmt.Errorf("agent %s uses no mcp", agent)
		}
		sort.Strings(used)
		return nil, fmt.Errorf("agent %s does not use mcp %s: it uses %s", agent, name, strings.Join(used, ", "))
	})
	if err != nil {
		return err
	}
	if done, err := dryrun.Finish(c); done {
		return err
	}
	fmt.Fprintf(out, "Removed mcp %s from agent %s/%s\n", name, ns, agent)
	return finish(ctx, out, c, a, timeout)
}

// pickMCP returns the MCP that add takes: the one named, or else one of
// the project's that ask returns. ask is nil when there is nobody to ask.
func pickMCP(ctx context.Context, c client.Client, ns string, args []string, ask func([]string) (string, error)) (string, error) {
	if len(args) > 0 {
		name := strings.TrimSpace(args[0])
		if name == "" {
			return "", errors.New("MCP is empty: name an MCP of the project, which `airo mcp list` shows")
		}
		return name, nil
	}
	refs, err := mcp.List(ctx, c, ns)
	if err != nil {
		return "", err
	}
	if len(refs) == 0 {
		return "", fmt.Errorf("project %s has no mcp: make one with `airo mcp create`", ns)
	}
	// Only the MCPs that agents can use are offered.
	names := make([]string, 0, len(refs))
	for _, r := range refs {
		if r.NotForAgents == "" {
			names = append(names, r.Name)
		}
	}
	if len(names) == 0 {
		return "", fmt.Errorf("project %s has no mcp that agents can use: `airo mcp list` shows the callers of each", ns)
	}
	if ask == nil {
		return "", fmt.Errorf("name the MCP to add: project %s has %s", ns, strings.Join(names, ", "))
	}
	return ask(names)
}

func newMCPCommand(flags *genericclioptions.ConfigFlags) *cobra.Command {
	var agent string
	cmd := &cobra.Command{
		Use:     "mcp",
		Aliases: []string{"mcps"},
		Short:   "Manage the MCPs an agent uses",
		Long: `Mcp lists, adds and removes the MCPs an Agent uses.

An MCP of a project allows tools of one of the tenant's Connections, and
airo mcp makes and lists them. An Agent that uses one calls those tools as
the connector's app, such as a GitHub App, and needs no credential of its
own. The Agent names the MCP in its tools, and the verbs change only those
entries.

Every verb acts on the Agent named with --agent (-a). Unlike airo chat, it
has no default agent, because add and remove change the Agent: without
--agent, airo asks on a terminal and fails elsewhere.`,
		Example: `  airo agent mcp list -a triager
  airo agent mcp add github-issues -a triager
  airo agent mcp remove github-issues -a triager`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				return cmd.Help()
			}
			return fmt.Errorf("unknown mcp verb %q: see `airo agent mcp --help` for verbs", args[0])
		},
	}

	// dry holds --dry-run and -o of the verbs that change the Agent.
	dry := map[*cobra.Command]*dryrun.Options{}
	// run resolves the Agent, then runs the verb until Ctrl-C.
	run := func(cmd *cobra.Command, verb func(ctx context.Context, t skillTarget) error) error {
		ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		t, err := target(ctx, cmd, flags, agent)
		if err != nil {
			return err
		}
		t.c = dry[cmd].Client(t.c)
		return verb(ctx, t)
	}

	list := &cobra.Command{
		Use:     "list --agent NAME",
		Aliases: []string{"ls"},
		Short:   "List the MCPs the agent uses",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return run(cmd, func(ctx context.Context, t skillTarget) error {
				return listMCPs(ctx, cmd.OutOrStdout(), cmd.ErrOrStderr(), t.c, t.ns, t.agent)
			})
		},
	}
	add := &cobra.Command{
		Use:     "add [MCP] --agent NAME",
		Aliases: []string{"a"},
		Short:   "Let the agent use an MCP of its project",
		Long: `Add puts an MCP of the project in the Agent's tools. The project must have
the MCP: airo mcp list shows them. An MCP that is not ready is added, and
the agent can use it once it is.

Without MCP, airo asks on a terminal which of the project's MCPs to add, of
those that agents can use, and fails elsewhere.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			c, ns, err := connect(flags)
			if err != nil {
				return err
			}
			// The MCP is chosen before the agent is asked for, so that a
			// project without MCPs fails first.
			var ask func([]string) (string, error)
			if ui.Interactive(cmd.InOrStdin(), cmd.OutOrStdout()) && ui.IsTerminal(cmd.ErrOrStderr()) {
				ask = func(names []string) (string, error) {
					name, err := picker.One(ctx, cmd.InOrStdin(), cmd.ErrOrStderr(), "mcp", names, -1)
					if err == nil && name == "" {
						err = errors.New("no mcp chosen: name one as the argument")
					}
					return name, err
				}
			}
			name, err := pickMCP(ctx, c, ns, args, ask)
			if err != nil {
				return err
			}
			t, err := target(ctx, cmd, flags, agent)
			if err != nil {
				return err
			}
			return addMCP(ctx, cmd.OutOrStdout(), dry[cmd].Client(t.c), t.ns, t.agent, name, readyTimeout)
		},
	}
	remove := &cobra.Command{
		Use:     "remove MCP --agent NAME",
		Aliases: []string{"rm"},
		Short:   "Stop the agent from using an MCP",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return run(cmd, func(ctx context.Context, t skillTarget) error {
				return removeMCP(ctx, cmd.OutOrStdout(), t.c, t.ns, t.agent, args[0], readyTimeout)
			})
		},
	}
	add.ValidArgsFunction = completeProjectMCPs(flags)
	remove.ValidArgsFunction = completeUsedMCPs(flags)
	// Each verb holds --agent itself, so that its help lists the flag.
	for _, verb := range []*cobra.Command{list, add, remove} {
		verb.Flags().StringVarP(&agent, "agent", "a", "", "name of the Agent to change; asked on a terminal when not given")
		generic.CompleteFlag(verb, "agent", CompleteAgents(flags))
		if verb != list {
			dry[verb] = dryrun.AddFlags(verb)
		}
	}
	ui.Require(needsAgentMCPs, list, add, remove)
	cmd.AddCommand(list, add, remove)
	return cmd
}
