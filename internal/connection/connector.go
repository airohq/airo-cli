package connection

import (
	"context"
	"fmt"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/cli-runtime/pkg/genericclioptions"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/airohq/airo-cli/internal/choice"
	"github.com/airohq/airo-cli/internal/condition"
	"github.com/airohq/airo-cli/internal/generic"
	"github.com/airohq/airo-cli/internal/ui"
)

// The kind of the integrations the platform offers, such as Airo's Slack
// app, named only here (connection-operator API v1alpha1). It is
// cluster-scoped: whoever runs the platform creates Connectors, and every
// tenant may use them.
var connectorGVK = schema.GroupVersionKind{Group: "airohq.dev", Version: "v1alpha1", Kind: "Connector"}

const connectorResource = "connectors.airohq.dev"

// Connector is what a client reads of a Connector. The operator publishes
// what the connector offers in its status; clients build their choices from
// it and know no connector themselves.
type Connector struct {
	Name, Type, Description string
	Ready                   condition.Ready
	// Presets are the sets of events the connector offers, in the
	// operator's order.
	Presets []Preset
}

// Preset is a named set of a connector's events, such as Slack's mentions,
// with the Trigger fields that take them. An empty field keeps a Trigger's
// default: no filter takes every event, and no message sends the event as
// JSON.
type Preset struct {
	Name, Description string
	Filter, Message   string
	// SessionCreate is a Trigger's session.create, such as Never.
	SessionCreate string
}

var connectors = choice.Kind{
	Noun: "connector", Plural: "connectors", Flag: "--connector",
	Note:    connectorNote,
	Missing: "who runs the platform adds them",
}

func connectorNote(u *unstructured.Unstructured) string {
	c := connectorOf(u)
	n := c.Description
	if c.Ready.Seen && !c.Ready.True {
		if n != "" {
			n += ", "
		}
		n += "not ready"
	}
	return n
}

func connectorOf(u *unstructured.Unstructured) Connector {
	c := Connector{Name: u.GetName(), Ready: condition.ReadyOf(u)}
	c.Type, _, _ = unstructured.NestedString(u.Object, "spec", "type")
	c.Description = textAt(u, "spec", "description")
	presets, _, _ := unstructured.NestedSlice(u.Object, "status", "presets")
	for _, p := range presets {
		m, ok := p.(map[string]any)
		if !ok {
			continue
		}
		var ps Preset
		ps.Name, _, _ = unstructured.NestedString(m, "name")
		ps.Description, _, _ = unstructured.NestedString(m, "description")
		// Shown on the terminal; the filter and message go back to the
		// cluster unchanged.
		ps.Name, ps.Description = ui.Text(ps.Name), ui.Text(ps.Description)
		ps.Filter, _, _ = unstructured.NestedString(m, "trigger", "filter")
		ps.Message, _, _ = unstructured.NestedString(m, "trigger", "message")
		ps.SessionCreate, _, _ = unstructured.NestedString(m, "trigger", "session", "create")
		if ps.Name != "" {
			c.Presets = append(c.Presets, ps)
		}
	}
	return c
}

// errNoConnectors is the error of a cluster that serves no Connector kind.
var errNoConnectors = fmt.Errorf("the cluster does not serve %s: its connection-operator is older than this airo", connectorResource)

func listConnectors(ctx context.Context, c client.Client, tenant string) ([]unstructured.Unstructured, error) {
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(connectorGVK.GroupVersion().WithKind(connectorGVK.Kind + "List"))
	if err := c.List(ctx, list); err != nil {
		if meta.IsNoMatchError(err) {
			return nil, errNoConnectors
		}
		return nil, needsConnections.ExplainTenant(tenant, "connectors", fmt.Errorf("list the connectors: %w", err))
	}
	return list.Items, nil
}

// chooseConnector returns the Connector that name names, or the one pick
// returns, or in a script the cluster's only one.
func chooseConnector(ctx context.Context, c client.Client, tenant, name string, pick choice.Pick) (Connector, error) {
	items, err := listConnectors(ctx, c, tenant)
	if err != nil {
		return Connector{}, err
	}
	u, err := choice.Choose(items, connectors, "the cluster", name, pick)
	if err != nil {
		return Connector{}, err
	}
	return connectorOf(u), nil
}

// ConnectorOf returns the Connector a Connection of tenant uses.
func ConnectorOf(ctx context.Context, c client.Client, tenant string, conn Info) (Connector, error) {
	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(connectorGVK)
	err := c.Get(ctx, client.ObjectKey{Name: conn.Connector}, u)
	switch {
	case meta.IsNoMatchError(err):
		return Connector{}, errNoConnectors
	case apierrors.IsNotFound(err):
		return Connector{}, fmt.Errorf("connection %s uses connector %s, which the cluster does not have", conn.Name, conn.Connector)
	case err != nil:
		return Connector{}, needsConnections.ExplainTenant(tenant, "connectors", fmt.Errorf("get connector %s: %w", conn.Connector, err))
	}
	return connectorOf(u), nil
}

// CompleteConnectors lists the cluster's Connectors for a shell completion.
func CompleteConnectors(flags *genericclioptions.ConfigFlags) func(string) []string {
	return generic.Names(flags, connectorResource, nil)
}

// CompletePresets lists the names of every Connector's presets for a shell
// completion.
func CompletePresets(flags *genericclioptions.ConfigFlags) func(string) []string {
	return func(prefix string) []string {
		if !generic.PrepareCompletion(flags) {
			return nil
		}
		cfg, err := flags.ToRESTConfig()
		if err != nil {
			return nil
		}
		c, err := client.New(cfg, client.Options{})
		if err != nil {
			return nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		items, err := listConnectors(ctx, c, "")
		if err != nil {
			return nil
		}
		var names []string
		for i := range items {
			for _, p := range connectorOf(&items[i]).Presets {
				names = append(names, p.Name)
			}
		}
		return generic.WithPrefix(names, prefix)
	}
}
