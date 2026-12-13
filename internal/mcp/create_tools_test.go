package mcp

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/airohq/airo-cli/internal/await"
	"github.com/airohq/airo-cli/internal/wizard"
)

// listingConnection is a Connection of tenant acme that lists two tools of
// its app.
func listingConnection(name string) *unstructured.Unstructured {
	c := connectionObject("acme", name)
	c.Object["status"] = map[string]any{"mcp": map[string]any{
		"listedTime": "2026-01-12T09:00:00Z",
		"tools": []any{
			map[string]any{"name": "get_issue", "description": "Get the details of an issue."},
			map[string]any{"name": "list_issues"},
		},
	}}
	return c
}

// wizardCreate runs the wizard of create with the answers, and returns the
// MCP's spec as JSON, the questions and the output.
func wizardCreate(t *testing.T, conn *unstructured.Unstructured, answers string, o options) (spec, asked, out string) {
	t.Helper()
	c := fake.NewClientBuilder().WithObjects(conn).Build()
	var prompts, printed bytes.Buffer
	w := wizard.Plain(t.Context(), strings.NewReader(answers), &prompts)
	// The fake cluster never sets a status, which the wizard waits for, so
	// the wait is short and its error is not the test's.
	o.connection, o.wait = conn.GetName(), await.Unset(20*time.Millisecond)
	_ = create(t.Context(), &printed, c, w, "acme", "acme-default", "github", o)
	got := &unstructured.Unstructured{}
	got.SetGroupVersionKind(mcpGVK)
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: "acme-default", Name: "github"}, got); err != nil {
		t.Fatalf("%v, after asking %q", err, prompts.String())
	}
	raw, _ := json.Marshal(got.Object["spec"])
	return string(raw), prompts.String(), printed.String()
}

func TestWizardAsksForTheToolsAConnectionLists(t *testing.T) {
	const all = `{"connection":"acme-github"}`
	for answers, want := range map[string]string{
		"\n":       all, // Enter keeps every tool.
		"y\n":      all,
		"n\n2\n":   `{"connection":"acme-github","tools":["list_issues"]}`,
		"n\n2,1\n": `{"connection":"acme-github","tools":["list_issues","get_issue"]}`,
		// The last row takes names the list lacks, each once.
		"n\n3\n\n get_me, list_issues ,get_me\n": `{"connection":"acme-github","tools":["get_me","list_issues"]}`,
	} {
		spec, asked, out := wizardCreate(t, listingConnection("acme-github"), answers, options{})
		if spec != want {
			t.Errorf("answers %q: spec = %s, want %s, after asking %q", answers, spec, want, asked)
		}
		if !strings.Contains(asked, "Allow every tool of acme-github, which lists 2? (Y/n)") {
			t.Errorf("answers %q: asked %q, want the question on every tool", answers, asked)
		}
		if want != all && !strings.Contains(asked, "get_issue (Get the details of an issue.)") {
			t.Errorf("answers %q: the checklist %q lacks a tool with its description", answers, asked)
		}
		// A name the Connection does not list is allowed, with a note.
		if warned := strings.Contains(out, "does not list get_me among the tools of its app"); warned != strings.Contains(want, "get_me") {
			t.Errorf("answers %q: output %q, warned = %v", answers, out, warned)
		}
	}
}

func TestWizardAsksForNamesWhereNoToolsAreListed(t *testing.T) {
	for answers, want := range map[string]string{
		"\n":              `{"connection":"acme-slack"}`,
		"post, read ,,\n": `{"connection":"acme-slack","tools":["post","read"]}`,
	} {
		spec, asked, out := wizardCreate(t, connectionObject("acme", "acme-slack"), answers, options{})
		if spec != want || !strings.Contains(asked, "empty for every tool") {
			t.Errorf("answers %q: spec = %s, want %s, after asking %q", answers, spec, want, asked)
		}
		if strings.Contains(out, "does not list") {
			t.Errorf("answers %q: output %q warns without a list", answers, out)
		}
	}
}

func TestToolsFlagAnswersTheWizard(t *testing.T) {
	spec, asked, _ := wizardCreate(t, listingConnection("acme-github"), "", options{tools: []string{"get_issue"}, toolsGiven: true})
	if spec != `{"connection":"acme-github","tools":["get_issue"]}` || strings.Contains(asked, "tool") {
		t.Errorf("spec = %s, after asking %q, want no question on tools", spec, asked)
	}
}

func TestCreateNotesAToolTheConnectionDoesNotList(t *testing.T) {
	c := fake.NewClientBuilder().WithObjects(listingConnection("acme-github")).Build()
	var out bytes.Buffer
	o := options{connection: "acme-github", tools: []string{"list_issues", "get_me", "delete_repo"}, wait: await.Unset(await.DefaultTimeout)}
	if err := create(t.Context(), &out, c, nil, "acme", "acme-default", "github", o); err != nil {
		t.Fatal(err)
	}
	want := "  ! connection acme-github does not list get_me, delete_repo among the tools of its app. A person may still have them: see the list with `airo connection get acme-github -o yaml`\n"
	if !strings.Contains(out.String(), want) {
		t.Errorf("output:\n%s\nwant the line:\n%s", &out, want)
	}
}
