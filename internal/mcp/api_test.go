package mcp

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// What another command, such as airo agent create --mcp, reads of the
// project's MCPs.
func TestRefsOfTheProjectsMCPs(t *testing.T) {
	c := fake.NewClientBuilder().WithObjects(
		mcpObject("github-issues", true, "list_issues", "get_issue"),
		mcpObject("github", false),
		mcpObject("github-all", true, "a", "b", "c", "d", "e"),
	).Build()
	refs, err := List(context.Background(), c, "acme-default")
	if err != nil {
		t.Fatal(err)
	}
	var notes []string
	for _, r := range refs {
		notes = append(notes, r.Name+": "+r.Note())
	}
	want := []string{
		"github: acme-github, all tools, not ready",
		"github-all: acme-github, 5 tools",
		"github-issues: acme-github, tools: list_issues, get_issue",
	}
	if !slices.Equal(notes, want) {
		t.Errorf("refs = %q, want %q", notes, want)
	}

	ref, err := Get(context.Background(), c, "acme-default", "github")
	if err != nil || ref.Ready || ref.Why != "waiting for the connection" {
		t.Errorf("Get = %+v, %v, want an MCP that waits for the connection", ref, err)
	}
	_, err = Get(context.Background(), c, "acme-default", "gone")
	if err == nil || !strings.Contains(err.Error(), "project acme-default has no mcp gone: list them with `airo mcp list`") {
		t.Errorf("Get = %v, want an error that names the mcp and airo mcp list", err)
	}
}

func TestUnavailable(t *testing.T) {
	forbidden := apierrors.NewForbidden(schema.GroupResource{Group: mcpGVK.Group, Resource: "mcps"}, "", errors.New("not allowed"))
	for name, tc := range map[string]struct {
		err  error
		want bool
	}{
		"the cluster refuses the person": {needsMCP.Explain("acme-default", "MCPs", forbidden), true},
		"the cluster serves no MCPs":     {notServed(), true},
		"the cluster did not answer":     {errors.New("connection refused"), false},
		"the project has MCPs to offer":  {nil, false},
	} {
		if got := Unavailable(tc.err); got != tc.want {
			t.Errorf("%s: Unavailable = %v, want %v", name, got, tc.want)
		}
	}
}
