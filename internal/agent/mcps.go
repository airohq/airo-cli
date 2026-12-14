package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/airohq/airo-cli/internal/mcp"
	"github.com/airohq/airo-cli/internal/ui"
	"github.com/airohq/airo-cli/internal/wizard"
)

// mcpServerKind is the kind an Agent names to use an MCP (kagent Agent
// v1alpha3, spec.template.inline.tools). The platform writes one for each
// MCP of a project, under the MCP's name.
const mcpServerKind = "RemoteMCPServer"

// --mcp adds these to agent create.
var needsMCPs = ui.Requirements{Capabilities: []string{"connections", "mcp"}}

// mcpNames are the names --mcp gives, each once, or an error for an empty
// one. It reads nothing, so it fails before anything is asked or sent.
func mcpNames(args []string) ([]string, error) {
	var names []string
	for _, arg := range args {
		name := strings.TrimSpace(arg)
		if name == "" {
			return nil, errors.New("`--mcp` is empty: name an MCP of the project, which `airo mcp list` shows")
		}
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return names, nil
}

// namedMCPs reads the project's MCPs that --mcp names. One the project
// lacks is an error: the Agent would name a server that does not exist.
func namedMCPs(ctx context.Context, c client.Client, ns string, args []string) ([]mcp.Ref, error) {
	names, err := mcpNames(args)
	if err != nil {
		return nil, err
	}
	refs := make([]mcp.Ref, 0, len(names))
	for _, name := range names {
		ref, err := mcp.Get(ctx, c, ns, name)
		if err != nil {
			return nil, err
		}
		if err := forAgents(ref); err != nil {
			return nil, err
		}
		refs = append(refs, ref)
	}
	return refs, nil
}

// forAgents is an error for an MCP the project's agents cannot use, such
// as one of a service that takes only a person's own account. An Agent that
// named it would get a tool that never works.
func forAgents(ref mcp.Ref) error {
	if ref.NotForAgents == "" {
		return nil
	}
	return fmt.Errorf("an agent cannot use mcp %s: %s", ref.Name, ref.NotForAgents)
}

// askMCPs offers the project's MCPs, and returns the ones the person
// checks. One that agents cannot use is shown, and cannot be checked. It
// asks nothing in a project without an MCP for agents, or where the cluster
// does not let the person list them, as in a tenant without the capability.
func askMCPs(ctx context.Context, w *wizard.Wizard, c client.Client, ns string) ([]mcp.Ref, error) {
	refs, err := mcp.List(ctx, c, ns)
	if mcp.Unavailable(err) || (err == nil && len(refs) == 0) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(refs, func(r mcp.Ref) bool { return r.NotForAgents == "" }) {
		return nil, nil
	}
	// The agent acts at the service with what it gets here, so the answer
	// defaults to no (DESIGN.md#arguments-and-flags).
	use, err := w.Confirm("Let the agent use MCPs of the project?", false)
	if err != nil || !use {
		return nil, err
	}
	rows := make([]wizard.Option, 0, len(refs))
	for _, r := range refs {
		rows = append(rows, wizard.Option{Name: r.Name, Note: r.Note(), Disabled: disabledFor(r)})
	}
	names, _, err := w.PickMany("MCPs the agent may use", rows, "")
	if err != nil {
		return nil, err
	}
	var chosen []mcp.Ref
	for _, r := range refs {
		if slices.Contains(names, r.Name) {
			chosen = append(chosen, r)
		}
	}
	return chosen, nil
}

// disabledFor is the short reason a list gives for an MCP that agents
// cannot use, or nothing for one they can.
func disabledFor(r mcp.Ref) string {
	switch {
	case r.NotForAgents == "":
		return ""
	case r.ForPeople:
		return "for people only"
	}
	return "nobody can use it"
}

// setMCPs puts the MCPs in a new Agent's tools.
func setMCPs(a *unstructured.Unstructured, refs []mcp.Ref) error {
	if len(refs) == 0 {
		return nil
	}
	entries := make([]any, 0, len(refs))
	for _, r := range refs {
		entries = append(entries, mcpEntry(r.Name))
	}
	return unstructured.SetNestedSlice(a.Object, entries, "spec", "template", "inline", "tools")
}

// mcpEntry is an MCP as kagent's Agent v1alpha3 holds it, in
// spec.template.inline.tools. The server has no apiGroup: kagent's
// admission refuses an Agent that names one.
func mcpEntry(name string) map[string]any {
	return map[string]any{"mcp": map[string]any{
		"server": map[string]any{"kind": mcpServerKind, "name": name},
	}}
}

// printMCPs shows the new Agent's MCPs, and which of them are not ready.
// The Agent refers to them by name, so one works once it is ready.
func printMCPs(out io.Writer, refs []mcp.Ref) {
	styles := ui.NewStyles(out)
	for _, r := range refs {
		fmt.Fprintf(out, "  mcp:      %s  %s\n", r.Name, ui.Text(r.Note()))
		if !r.Ready {
			text := fmt.Sprintf("mcp %s is not ready: %s. The agent can use it once it is: see why with %s",
				r.Name, ui.Text(r.Why), ui.Code("airo mcp describe "+r.Name))
			fmt.Fprintln(out, "  "+styles.NeedsAttention(styles.Message(text)))
		}
	}
}
