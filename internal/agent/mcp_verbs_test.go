package agent

import (
	"bytes"
	"context"
	"reflect"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// agentWithTools is an Agent with its own template and the tools given.
func agentWithTools(tools ...any) *unstructured.Unstructured {
	inline := map[string]any{"systemPrompt": "You triage."}
	if len(tools) > 0 {
		inline["tools"] = tools
	}
	return resource(agentGVK, "my-agent", map[string]any{
		"harnessRef": map[string]any{"name": "main"},
		"template":   map[string]any{"inline": inline},
	})
}

// otherTool is a tools entry that is no MCP of the project.
func otherTool() map[string]any {
	return map[string]any{"mcp": map[string]any{
		"server":    map[string]any{"kind": "MCPServer", "name": "files"},
		"toolNames": []any{"read"},
	}}
}

func TestMCPAddListRemove(t *testing.T) {
	ctx := context.Background()
	c := fake.NewClientBuilder().WithObjects(agentWithTools(otherTool()),
		projectMCP("github-issues", true, "list_issues", "get_issue"), projectMCP("slack", false)).Build()

	var out bytes.Buffer
	if err := ignoreNoStatus(addMCP(ctx, &out, c, "team", "my-agent", "github-issues", 0)); err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{
		"Added mcp github-issues to agent team/my-agent\n",
		"  mcp:      github-issues  acme-github, tools: list_issues, get_issue\n",
	} {
		if !strings.Contains(out.String(), line) {
			t.Errorf("output %q lacks %q", out.String(), line)
		}
	}
	// An MCP that is not ready is added, with a line that says why.
	out.Reset()
	if err := ignoreNoStatus(addMCP(ctx, &out, c, "team", "my-agent", "slack", 0)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "! mcp slack is not ready: waiting for the connection") {
		t.Errorf("output %q does not say that slack is not ready", out.String())
	}
	// The tool that is no MCP stays, with its own fields.
	want := []any{otherTool(), serverEntry("github-issues"), serverEntry("slack")}
	if got := toolsOf(t, c); !reflect.DeepEqual(got, want) {
		t.Errorf("tools = %v, want %v", got, want)
	}

	// Adding one the agent uses changes nothing, and says so.
	out.Reset()
	if err := addMCP(ctx, &out, c, "team", "my-agent", "slack", 0); err != nil || !strings.Contains(out.String(), "uses mcp slack already") {
		t.Errorf("add again = %v with output %q, want a note and no error", err, out.String())
	}
	if got := toolsOf(t, c); !reflect.DeepEqual(got, want) {
		t.Errorf("tools after adding again = %v, want %v", got, want)
	}
	// One the project lacks is refused.
	if err := addMCP(ctx, &out, c, "team", "my-agent", "gone", 0); err == nil || !strings.Contains(err.Error(), "project team has no mcp gone") {
		t.Errorf("add gone = %v, want an error that names the mcp", err)
	}

	// The list shows the MCPs only, and one whose MCP is gone.
	mcpObj := projectMCP("slack", false)
	if err := c.Delete(ctx, mcpObj); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := listMCPs(ctx, &out, &bytes.Buffer{}, c, "team", "my-agent"); err != nil {
		t.Fatal(err)
	}
	wantList := "NAME            CONNECTION    TOOLS   READY\n" +
		"github-issues   acme-github   2       True\n" +
		"slack           -             -       no such mcp\n"
	if out.String() != wantList {
		t.Errorf("list = %q, want %q", out.String(), wantList)
	}

	// Remove works for an MCP the project no longer has.
	out.Reset()
	if err := ignoreNoStatus(removeMCP(ctx, &out, c, "team", "my-agent", "slack", 0)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Removed mcp slack from agent team/my-agent\n") {
		t.Errorf("output %q lacks the removal", out.String())
	}
	err := removeMCP(ctx, &out, c, "team", "my-agent", "files", 0)
	if err == nil || !strings.Contains(err.Error(), "does not use mcp files: it uses github-issues") {
		t.Errorf("remove files = %v, want an error that names the agent's MCPs", err)
	}
	if err := ignoreNoStatus(removeMCP(ctx, &out, c, "team", "my-agent", "github-issues", 0)); err != nil {
		t.Fatal(err)
	}
	if got, want := toolsOf(t, c), []any{otherTool()}; !reflect.DeepEqual(got, want) {
		t.Errorf("tools = %v, want %v", got, want)
	}
	if err := removeMCP(ctx, &out, c, "team", "my-agent", "slack", 0); err == nil || !strings.Contains(err.Error(), "uses no mcp") {
		t.Errorf("remove from none = %v, want an error", err)
	}

	// An agent without MCPs lists nothing, and says how to add one.
	var hint bytes.Buffer
	out.Reset()
	if err := listMCPs(ctx, &out, &hint, c, "team", "my-agent"); err != nil || out.Len() != 0 || !strings.Contains(hint.String(), "airo agent mcp add MCP --agent my-agent") {
		t.Errorf("list of none = %v, %q and hint %q", err, out.String(), hint.String())
	}
}

func TestMCPRemoveOfTheLastLeavesNoTools(t *testing.T) {
	ctx := context.Background()
	c := fake.NewClientBuilder().WithObjects(agentWithTools(serverEntry("github"))).Build()
	if err := ignoreNoStatus(removeMCP(ctx, &bytes.Buffer{}, c, "team", "my-agent", "github", 0)); err != nil {
		t.Fatal(err)
	}
	a := resource(agentGVK, "my-agent", nil)
	if err := c.Get(ctx, client.ObjectKeyFromObject(a), a); err != nil {
		t.Fatal(err)
	}
	if _, found, _ := unstructured.NestedFieldNoCopy(a.Object, "spec", "template", "inline", "tools"); found {
		t.Error("the agent keeps an empty tools list")
	}
}

func TestMCPVerbsRefuseATemplateAgent(t *testing.T) {
	a := resource(agentGVK, "my-agent", map[string]any{"template": map[string]any{"ref": map[string]any{"name": "shared"}}})
	c := fake.NewClientBuilder().WithObjects(a, projectMCP("github", true)).Build()
	err := addMCP(context.Background(), &bytes.Buffer{}, c, "team", "my-agent", "github", 0)
	if err == nil || !strings.Contains(err.Error(), "takes its tools from the AgentTemplate shared") {
		t.Errorf("add = %v, want an error for an agent with a template", err)
	}
}

func TestPickMCP(t *testing.T) {
	ctx := context.Background()
	c := fake.NewClientBuilder().WithObjects(projectMCP("slack", true), projectMCP("github", true)).Build()
	if name, err := pickMCP(ctx, c, "team", []string{" github "}, nil); err != nil || name != "github" {
		t.Errorf("pick = %q, %v, want the argument", name, err)
	}
	if _, err := pickMCP(ctx, c, "team", []string{" "}, nil); err == nil {
		t.Error("pick takes an empty name")
	}
	// Nobody to ask: the error names the project's MCPs.
	if _, err := pickMCP(ctx, c, "team", nil, nil); err == nil || !strings.Contains(err.Error(), "project team has github, slack") {
		t.Errorf("pick = %v, want an error that names the MCPs", err)
	}
	var asked []string
	name, err := pickMCP(ctx, c, "team", nil, func(names []string) (string, error) {
		asked = names
		return names[1], nil
	})
	if err != nil || name != "slack" || !reflect.DeepEqual(asked, []string{"github", "slack"}) {
		t.Errorf("pick = %q, %v after asking %v", name, err, asked)
	}
	empty := fake.NewClientBuilder().Build()
	if _, err := pickMCP(ctx, empty, "team", nil, nil); err == nil || !strings.Contains(err.Error(), "`airo mcp create`") {
		t.Errorf("pick in a project without MCPs = %v, want an error that names airo mcp create", err)
	}
}
