package agent

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/airohq/airo-cli/internal/wizard"
)

// The MCP kind as the cluster serves it. internal/mcp names it for the
// commands, and a test builds the objects it reads.
var testMCPGVK = schema.GroupVersionKind{Group: "mcp.airohq.dev", Version: "v1alpha1", Kind: "MCP"}

// projectMCP is an MCP of the project on the Connection acme-github, ready
// or waiting for its Connection.
func projectMCP(name string, ready bool, tools ...any) *unstructured.Unstructured {
	spec := map[string]any{"connection": "acme-github"}
	if len(tools) > 0 {
		spec["tools"] = tools
	}
	m := resource(testMCPGVK, name, spec)
	cond := map[string]any{"type": "Ready", "status": "True", "reason": "Ready"}
	if !ready {
		cond = map[string]any{"type": "Ready", "status": "False", "reason": "NotReady", "message": "waiting for the connection"}
	}
	m.Object["status"] = map[string]any{"conditions": []any{cond}}
	return m
}

// serverEntry is the tools entry of an Agent that uses the MCP name.
func serverEntry(name string) map[string]any {
	return map[string]any{"mcp": map[string]any{
		"server": map[string]any{"kind": "RemoteMCPServer", "name": name},
	}}
}

func toolsOf(t *testing.T, c client.Client) []any {
	t.Helper()
	tools, _, err := unstructured.NestedSlice(created(t, c).Object, "spec", "template", "inline", "tools")
	if err != nil {
		t.Fatal(err)
	}
	return tools
}

func TestCreateGivesTheAgentItsMCPs(t *testing.T) {
	c := fake.NewClientBuilder().WithObjects(harness("main", "claude"), model("sonnet"),
		projectMCP("github-issues", true, "list_issues", "get_issue"), projectMCP("github", false)).Build()
	// A name given twice is one entry.
	out, err := run(t, c, options{prompt: "You triage.", mcps: []string{"github-issues", "github", "github-issues"}})
	if err != nil {
		t.Fatal(err)
	}
	want := []any{serverEntry("github-issues"), serverEntry("github")}
	if got := toolsOf(t, c); !reflect.DeepEqual(got, want) {
		t.Errorf("tools = %v, want %v", got, want)
	}
	for _, line := range []string{
		"  mcp:      github-issues  acme-github, tools: list_issues, get_issue\n",
		"  mcp:      github  acme-github, all tools, not ready\n",
		"  ! mcp github is not ready: waiting for the connection. The agent can use it once it is: see why with `airo mcp describe github`\n",
	} {
		if !strings.Contains(out, line) {
			t.Errorf("output %q lacks %q", out, line)
		}
	}
	if strings.Contains(out, "mcp github-issues is not ready") {
		t.Errorf("output %q warns about a ready MCP", out)
	}

	// Without --mcp, a script gives the agent no tools.
	c = fake.NewClientBuilder().WithObjects(harness("main", "claude"), model("sonnet"), projectMCP("github", true)).Build()
	if out, err = run(t, c, options{prompt: "You triage."}); err != nil {
		t.Fatal(err)
	}
	if got := toolsOf(t, c); got != nil || strings.Contains(out, "mcp:") {
		t.Errorf("tools = %v and output %q, want no MCP", got, out)
	}
}

func TestCreateRefusesAnMCPTheProjectLacks(t *testing.T) {
	c := fake.NewClientBuilder().WithObjects(harness("main", "claude"), model("sonnet"), projectMCP("github", true)).Build()
	_, err := run(t, c, options{prompt: "You triage.", mcps: []string{"github", "gone"}})
	if err == nil || !strings.Contains(err.Error(), "project team has no mcp gone") || !strings.Contains(err.Error(), "`airo mcp list`") {
		t.Fatalf("create = %v, want an error that names the mcp gone and airo mcp list", err)
	}
	a := resource(agentGVK, "my-agent", nil)
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(a), a); !apierrors.IsNotFound(err) {
		t.Errorf("the agent exists after the refusal: %v", err)
	}

	if _, err := mcpNames([]string{"github", " "}); err == nil || !strings.Contains(err.Error(), "`--mcp` is empty") {
		t.Errorf("mcpNames = %v, want an error for an empty name", err)
	}
}

func TestWizardSkipsMCPsWhereThereAreNone(t *testing.T) {
	refused := fake.NewClientBuilder().WithObjects(projectMCP("github", true)).WithInterceptorFuncs(interceptor.Funcs{
		List: func(_ context.Context, _ client.WithWatch, list client.ObjectList, _ ...client.ListOption) error {
			return apierrors.NewForbidden(schema.GroupResource{Group: testMCPGVK.Group, Resource: "mcps"}, "", errors.New("not allowed"))
		},
	}).Build()
	for name, c := range map[string]client.Client{
		"a project without MCPs":          fake.NewClientBuilder().Build(),
		"a tenant without the capability": refused,
	} {
		var out bytes.Buffer
		w := wizard.Plain(context.Background(), strings.NewReader(""), &out)
		refs, err := askMCPs(context.Background(), w, c, "team")
		if err != nil || len(refs) != 0 || out.Len() != 0 {
			t.Errorf("%s: askMCPs = %v, %v and asked %q, want no question", name, refs, err, out.String())
		}
	}
}

func TestWizardOffersTheProjectsMCPs(t *testing.T) {
	c := fake.NewClientBuilder().WithObjects(harness("main", "claude"), model("sonnet"),
		projectMCP("slack", true), projectMCP("github-issues", true, "list_issues", "get_issue"), projectMCP("github", false)).Build()
	for answers, want := range map[string][]string{
		"\n":       nil, // Enter keeps the default: no MCPs.
		"n\n":      nil,
		"y\n2\n":   {"github-issues"},
		"y\n3,1\n": {"github", "slack"},
	} {
		var out bytes.Buffer
		w := wizard.Plain(context.Background(), strings.NewReader(answers), &out)
		refs, err := askMCPs(context.Background(), w, c, "team")
		if err != nil {
			t.Fatalf("answers %q: %v", answers, err)
		}
		var got []string
		for _, r := range refs {
			got = append(got, r.Name)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("answers %q chose %v, want %v", answers, got, want)
		}
		if want != nil && !strings.Contains(out.String(), "2. github-issues (acme-github, tools: list_issues, get_issue)") {
			t.Errorf("answers %q: the checklist %q lacks the MCP's connection and tools", answers, out.String())
		}
	}

	// The wizard of create asks after the skills, the harness and the
	// model, and puts the chosen MCP in the Agent.
	var out, asked bytes.Buffer
	w := wizard.Plain(context.Background(), strings.NewReader("\n1\n1\ny\n2\n"), &asked)
	err := create(context.Background(), &out, c, "team", "my-agent", options{prompt: "You triage."}, w, nil)
	if err != nil && !strings.Contains(err.Error(), "has no status") {
		t.Fatalf("create = %v, after asking %q", err, asked.String())
	}
	if got, want := toolsOf(t, c), []any{serverEntry("github-issues")}; !reflect.DeepEqual(got, want) {
		t.Errorf("tools = %v, want %v, after asking %q", got, want, asked.String())
	}

	// --mcp answers the question.
	asked.Reset()
	c = fake.NewClientBuilder().WithObjects(harness("main", "claude"), model("sonnet"), projectMCP("github", true), projectMCP("slack", true)).Build()
	w = wizard.Plain(context.Background(), strings.NewReader("\n1\n1\n"), &asked)
	err = create(context.Background(), &out, c, "team", "my-agent", options{prompt: "You triage.", mcps: []string{"slack"}}, w, nil)
	if err != nil && !strings.Contains(err.Error(), "has no status") {
		t.Fatalf("create = %v, after asking %q", err, asked.String())
	}
	if got, want := toolsOf(t, c), []any{serverEntry("slack")}; !reflect.DeepEqual(got, want) || strings.Contains(asked.String(), "MCP") {
		t.Errorf("tools = %v, want %v, and asked %q, want no question on MCPs", got, want, asked.String())
	}
}
