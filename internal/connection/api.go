package connection

import (
	"context"
	"fmt"
	"strings"

	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/cli-runtime/pkg/genericclioptions"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/airohq/airo-cli/internal/choice"
	"github.com/airohq/airo-cli/internal/condition"
	"github.com/airohq/airo-cli/internal/generic"
)

// Info is what another command, such as airo trigger create, reads of a
// Connection.
type Info struct {
	Name, Connector string
	// Account is the connected account's name, such as a Slack workspace's.
	Account string
	Ready   condition.Ready
	// ReplyModes are the places a reply can go, such as thread and channel,
	// with the default first. Empty for a connector that can't reply.
	ReplyModes []string
	// Tools are the tools the service's MCP endpoint offers the
	// connector's app in the account, by name. ToolsListed says whether
	// the cluster has listed them: a connector without an MCP endpoint, or
	// a Connection that is not ready, has no list. A person who calls the
	// endpoint as themselves may have tools the list lacks.
	Tools       []Tool
	ToolsListed bool
}

// Tool is one tool of a service's MCP endpoint.
type Tool struct {
	Name, Description string
}

// Find returns the Connection name, for a command that goes on without it:
// ok is false when the cluster has none of that name or does not show it.
func Find(ctx context.Context, c client.Client, name string) (i Info, ok bool) {
	conn := &unstructured.Unstructured{}
	conn.SetGroupVersionKind(connectionGVK)
	if err := c.Get(ctx, client.ObjectKey{Name: name}, conn); err != nil {
		return Info{}, false
	}
	return infoOf(conn), true
}

// MCPAccess is what a connector says about its service's MCP endpoint.
type MCPAccess struct {
	// Known is false when the cluster does not show the Connector. The
	// rest then says nothing. A Connector without an MCP endpoint is
	// known, and serves nobody.
	Known bool
	// People says that people call the endpoint as themselves, and Agents
	// that the connector's app calls it for a project's agents.
	People, Agents bool
	// Resources names what an MCP of the connector can be limited to, in
	// the plural, such as repositories. Empty means it cannot be limited.
	Resources string
}

// MCPAccessOf reads who can call the MCP endpoint of the connector name,
// for a command that goes on without the answer.
func MCPAccessOf(ctx context.Context, c client.Client, name string) MCPAccess {
	if name == "" {
		return MCPAccess{}
	}
	conn := &unstructured.Unstructured{}
	conn.SetGroupVersionKind(connectorGVK)
	if err := c.Get(ctx, client.ObjectKey{Name: name}, conn); err != nil {
		return MCPAccess{}
	}
	a := MCPAccess{Known: true}
	a.People = textAt(conn, "status", "mcp", "personalAccounts", "credentialProvider") != ""
	_, a.Agents, _ = unstructured.NestedMap(conn.Object, "status", "mcp", "app")
	// One word on one line, whatever the cluster holds.
	a.Resources = strings.Join(strings.Fields(textAt(conn, "status", "mcp", "app", "resources")), " ")
	return a
}

var connections = choice.Kind{
	Noun: "connection", Plural: "connections", Flag: "--connection",
	Note:    note,
	Missing: "create one with `airo connection create`",
}

// note says what a Connection connects, in the list of choices.
func note(conn *unstructured.Unstructured) string {
	i := infoOf(conn)
	n := i.Connector
	if i.Account != "" {
		n += ", " + i.Account
	}
	if !i.Ready.True {
		n += ", not ready"
	}
	return n
}

// Choose returns the tenant's Connection that name names, or the one pick
// returns, or in a script the tenant's only one.
func Choose(ctx context.Context, c client.Client, tenant, name string, pick choice.Pick) (Info, error) {
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(connectionGVK.GroupVersion().WithKind(connectionGVK.Kind + "List"))
	if err := c.List(ctx, list, client.MatchingLabels{tenantLabel: tenant}); err != nil {
		if meta.IsNoMatchError(err) {
			return Info{}, fmt.Errorf("the cluster does not serve %s: connections may be turned off, or this airo does not match the cluster, update it", resource)
		}
		return Info{}, needsConnections.ExplainTenant(tenant, "connections", fmt.Errorf("list the connections of tenant %s: %w", tenant, err))
	}
	conn, err := choice.Choose(list.Items, connections, "tenant "+tenant, name, pick)
	if err != nil {
		return Info{}, err
	}
	return infoOf(conn), nil
}

func infoOf(conn *unstructured.Unstructured) Info {
	i := Info{Name: conn.GetName(), Ready: condition.ReadyOf(conn)}
	i.Connector = textAt(conn, "spec", "connectorRef", "name")
	if i.Connector == "" {
		// A Connection stored before connectorRef existed.
		i.Connector = textAt(conn, "spec", "connector")
	}
	i.Account = textAt(conn, "status", "account", "name")
	def, _, _ := unstructured.NestedString(conn.Object, "status", "reply", "default")
	modes, _, _ := unstructured.NestedStringSlice(conn.Object, "status", "reply", "modes")
	if def != "" {
		i.ReplyModes = append(i.ReplyModes, def)
	}
	for _, m := range modes {
		if m != def {
			i.ReplyModes = append(i.ReplyModes, m)
		}
	}
	_, i.ToolsListed, _ = unstructured.NestedMap(conn.Object, "status", "mcp")
	tools, _, _ := unstructured.NestedSlice(conn.Object, "status", "mcp", "tools")
	for _, t := range tools {
		m, _ := t.(map[string]any)
		name, _ := m["name"].(string)
		if name == "" {
			continue
		}
		description, _ := m["description"].(string)
		i.Tools = append(i.Tools, Tool{Name: name, Description: description})
	}
	return i
}

// Complete lists the selected tenant's Connections for a shell completion,
// as --connection takes them.
func Complete(flags *genericclioptions.ConfigFlags, tenant func() string) func(string) []string {
	return generic.Names(flags, resource, func() string { return tenantLabel + "=" + tenant() })
}
