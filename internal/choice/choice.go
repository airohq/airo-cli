// Package choice resolves a resource a command refers to by name, such as
// an Agent's Harness or a Trigger's Connection: the name a flag gives, else
// a picker on a terminal, else the only one or the default
// (DESIGN.md#default-task).
package choice

import (
	"fmt"
	"sort"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// Kind is a kind a command refers to, as a person reads and names it.
type Kind struct {
	Noun, Plural string
	// Flag names the resource, such as --harness.
	Flag string
	// Marker is the annotation that marks the default of the kind with
	// "true", or empty for a kind without a default. The names are the
	// platform's, not a component's.
	Marker string
	// Note adds a word to a name in the list of choices, such as a
	// Harness's runtime. It may be nil.
	Note func(*unstructured.Unstructured) string
	// Missing ends the error for a scope without any, such as "an agent
	// needs one: ask who runs the platform".
	Missing string
}

// Pick asks a person to choose a name from a list, as wizard.Pick does.
type Pick func(noun string, names []string) (string, error)

// NewestDefault returns the item marked as the default with the annotation
// marker, or nil when none is. Of several, the newest wins, as with
// Kubernetes' default StorageClass: a project's people override the
// platform's default by marking their own, and two defaults are a normal
// state while someone moves from one to the other. The name decides between
// two of the same second, so the answer is the same on every run.
func NewestDefault(items []unstructured.Unstructured, marker string) *unstructured.Unstructured {
	var newest *unstructured.Unstructured
	for i := range items {
		item := &items[i]
		if marker == "" || item.GetAnnotations()[marker] != "true" {
			continue
		}
		if newest == nil {
			newest = item
			continue
		}
		at, than := item.GetCreationTimestamp(), newest.GetCreationTimestamp()
		if than.Before(&at) || (at.Equal(&than) && item.GetName() < newest.GetName()) {
			newest = item
		}
	}
	return newest
}

// Choose returns the item a command uses from items, which are every
// resource of the kind in where, such as "project acme-web". It honours an
// explicit name. With pick, it offers the items with the default first. A
// script, with a nil pick, accepts the only item or the default.
func Choose(items []unstructured.Unstructured, k Kind, where, name string, pick Pick) (*unstructured.Unstructured, error) {
	def := NewestDefault(items, k.Marker)
	var defaultLabel string
	var names []string
	byLabel := make(map[string]*unstructured.Unstructured, len(items))
	for i := range items {
		item := &items[i]
		if item.GetName() == name {
			return item, nil
		}
		n := item.GetName()
		if k.Note != nil && k.Note(item) != "" {
			n += " (" + k.Note(item) + ")"
		}
		if pick != nil && name == "" && item == def {
			defaultLabel = n + " (default)"
			byLabel[defaultLabel] = item
		} else {
			byLabel[n] = item
			names = append(names, n)
		}
	}
	sort.Strings(names)
	if defaultLabel != "" {
		names = append([]string{defaultLabel}, names...)
	}
	switch {
	case name != "" && len(names) == 0:
		return nil, fmt.Errorf("%s has no %s named %s, and no other", where, k.Noun, name)
	case name != "":
		return nil, fmt.Errorf("%s has no %s named %s: it has %s", where, k.Noun, name, strings.Join(names, ", "))
	case len(names) == 0:
		return nil, fmt.Errorf("%s has no %s, and %s", where, k.Noun, k.Missing)
	case len(names) == 1 && pick == nil:
		return &items[0], nil
	}
	if pick != nil {
		selected, err := pick(k.Noun, names)
		if err != nil {
			return nil, err
		}
		return byLabel[selected], nil
	}
	if def != nil {
		return def, nil
	}
	return nil, fmt.Errorf("%s has %d %s and no default, name one with `%s`: %s", where, len(names), k.Plural, k.Flag, strings.Join(names, ", "))
}
