package connection

import (
	"context"
	"fmt"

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
}

var connections = choice.Kind{
	Noun: "connection", Plural: "connections", Flag: "--connection",
	Note:    note,
	Missing: "create one with airo connection create",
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
	i.Connector, _, _ = unstructured.NestedString(conn.Object, "spec", "connectorRef", "name")
	if i.Connector == "" {
		// A Connection stored before connectorRef existed.
		i.Connector, _, _ = unstructured.NestedString(conn.Object, "spec", "connector")
	}
	i.Account, _, _ = unstructured.NestedString(conn.Object, "status", "account", "name")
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
	return i
}

// Complete lists the selected tenant's Connections for a shell completion,
// as --connection takes them.
func Complete(flags *genericclioptions.ConfigFlags, tenant func() string) func(string) []string {
	return generic.Names(flags, resource, func() string { return tenantLabel + "=" + tenant() })
}
