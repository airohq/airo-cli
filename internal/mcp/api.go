package mcp

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/cli-runtime/pkg/genericclioptions"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/airohq/airo-cli/internal/generic"
)

// Ref is what another command reads of an MCP it refers to, such as the
// MCPs of airo agent create --mcp.
type Ref struct {
	Name, Connection string
	// Tools are the tools the MCP allows. None means every tool.
	Tools []string
	// Resources are the resources of the account the MCP is limited to.
	// None means the whole account.
	Resources []string
	// Ready is the MCP's Ready condition, and Why its reason when not.
	Ready bool
	Why   string
	// NotForAgents says why the project's agents cannot use the MCP, such
	// as one of a service that takes only a person's own account. Empty
	// means they can. ForPeople says people can use it.
	NotForAgents string
	ForPeople    bool
}

// Note says what the MCP gives, in a list of choices: its Connection and
// its tools.
func (r Ref) Note() string {
	n := r.Connection
	switch {
	case len(r.Tools) == 0:
		n += ", all tools"
	case len(r.Tools) > 4:
		n += fmt.Sprintf(", %d tools", len(r.Tools))
	default:
		n += ", tools: " + strings.Join(r.Tools, ", ")
	}
	switch {
	case len(r.Resources) > 4:
		n += fmt.Sprintf(", %d resources", len(r.Resources))
	case len(r.Resources) > 0:
		n += ", only: " + strings.Join(r.Resources, ", ")
	}
	if !r.Ready {
		n += ", not ready"
	}
	return n
}

func refOf(i info) Ref {
	r := Ref{Name: i.name, Connection: i.connection, Tools: i.tools, Resources: i.resources, Ready: i.ready.True, NotForAgents: i.notFor(true), ForPeople: i.people}
	if !r.Ready {
		r.Why = i.ready.Message
		if r.Why == "" {
			r.Why = i.ready.Reason
		}
		if r.Why == "" {
			r.Why = "the cluster has not answered yet"
		}
	}
	return r
}

// Get returns the MCP name of the project ns, or an error that says how to
// list the project's MCPs.
func Get(ctx context.Context, c client.Client, ns, name string) (Ref, error) {
	i, err := get(ctx, c, ns, name)
	if err != nil {
		return Ref{}, err
	}
	return refOf(i), nil
}

// List returns the MCPs of the project ns, by name.
func List(ctx context.Context, c client.Client, ns string) ([]Ref, error) {
	items, err := list(ctx, c, ns)
	if err != nil {
		return nil, err
	}
	refs := make([]Ref, 0, len(items))
	for i := range items {
		refs = append(refs, refOf(infoOf(&items[i])))
	}
	sort.Slice(refs, func(i, j int) bool { return refs[i].Name < refs[j].Name })
	return refs, nil
}

// Unavailable says whether err means the project has no MCPs to offer: the
// cluster does not serve them, or refuses the person, as it does in a
// tenant without the capability. A command that only offers MCPs then goes
// on without them.
func Unavailable(err error) bool {
	return errors.Is(err, errNotServed) || apierrors.IsForbidden(err)
}

// Complete lists the selected project's MCPs for a shell completion, as
// --mcp takes them.
func Complete(flags *genericclioptions.ConfigFlags) func(string) []string {
	return generic.Names(flags, resource, nil)
}

// get reads the MCP name of the project ns.
func get(ctx context.Context, c client.Client, ns, name string) (info, error) {
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(mcpGVK)
	err := c.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, obj)
	switch {
	case apierrors.IsNotFound(err):
		return info{}, fmt.Errorf("project %s has no mcp %s: list them with `airo mcp list`", ns, name)
	case meta.IsNoMatchError(err):
		return info{}, notServed()
	case err != nil:
		return info{}, needsMCP.Explain(ns, "MCPs", fmt.Errorf("get mcp %s/%s: %w", ns, name, err))
	}
	return infoOf(obj), nil
}

// list reads the MCPs of the project ns.
func list(ctx context.Context, c client.Client, ns string) ([]unstructured.Unstructured, error) {
	items := &unstructured.UnstructuredList{}
	items.SetGroupVersionKind(mcpGVK.GroupVersion().WithKind(mcpGVK.Kind + "List"))
	if err := c.List(ctx, items, client.InNamespace(ns)); err != nil {
		if meta.IsNoMatchError(err) {
			return nil, notServed()
		}
		return nil, needsMCP.Explain(ns, "MCPs", fmt.Errorf("list the mcps of project %s: %w", ns, err))
	}
	return items.Items, nil
}

var errNotServed = fmt.Errorf("the cluster does not serve %s: MCPs may be turned off, or this airo does not match the cluster, update it", resource)

func notServed() error { return errNotServed }
