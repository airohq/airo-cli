package mcp

import (
	"bytes"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/airohq/airo-cli/internal/await"
	"github.com/airohq/airo-cli/internal/wizard"
)

// connectorObject is the Connector github as the cluster holds it, with
// what it says about its service's MCP endpoint.
func connectorObject(mcp map[string]any) *unstructured.Unstructured {
	c := &unstructured.Unstructured{}
	c.SetAPIVersion("airohq.dev/v1alpha1")
	c.SetKind("Connector")
	c.SetName("github")
	if mcp != nil {
		c.Object["status"] = map[string]any{"mcp": mcp}
	}
	return c
}

// What a Connector says about its MCP endpoint: limitable limits its
// agents to resources, as GitHub does, bothLimitable also people, and
// appOnly and peopleOnly limit nobody.
var (
	people1       = map[string]any{"credentialProvider": "github", "resourceScoping": false}
	limitable     = map[string]any{"url": "https://mcp.example.com/", "people": people1, "agents": map[string]any{"resourceScoping": true}}
	bothLimitable = map[string]any{"url": "https://mcp.example.com/", "people": map[string]any{"credentialProvider": "github", "resourceScoping": true}, "agents": map[string]any{"resourceScoping": true}}
	appOnly       = map[string]any{"url": "https://mcp.example.com/", "people": people1, "agents": map[string]any{"resourceScoping": false}}
	peopleOnly    = map[string]any{"url": "https://mcp.example.com/", "people": people1}
)

// callersOf sets who can use the MCP, as the cluster does.
func callersOf(m *unstructured.Unstructured, people, agents bool) *unstructured.Unstructured {
	m.Object["status"].(map[string]any)["callers"] = map[string]any{"people": people, "agents": agents}
	return m
}

func createdSpec(t *testing.T, c client.Client) map[string]any {
	t.Helper()
	got := &unstructured.Unstructured{}
	got.SetGroupVersionKind(mcpGVK)
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: "acme-default", Name: "shop"}, got); err != nil {
		t.Fatal(err)
	}
	spec, _ := got.Object["spec"].(map[string]any)
	return spec
}

func TestCreateWithResources(t *testing.T) {
	c := fake.NewClientBuilder().WithObjects(connectionObject("acme", "acme-github"), connectorObject(limitable)).Build()
	var out bytes.Buffer
	o := options{connection: "acme-github", resources: []string{" shop", "web", "shop"}, resourcesGiven: true, wait: await.Unset(await.DefaultTimeout)}
	if err := create(t.Context(), &out, c, nil, "acme", "acme-default", "shop", o); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := unstructured.NestedStringSlice(createdSpec(t, c), "resources"); strings.Join(got, ",") != "shop,web" {
		t.Errorf("resources = %v, want shop and web", got)
	}
	for _, want := range []string{"  resources:  shop, web\n", "Only the project's agents can use it", "airo agent mcp add shop --agent AGENT"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output:\n%s\nlacks %q", &out, want)
		}
	}
	if strings.Contains(out.String(), "airo mcp install") {
		t.Errorf("output names install for an MCP people cannot use:\n%s", &out)
	}
}

// Where the connector limits both callers, an MCP with resources is for
// both, and create names install as for any MCP.
func TestCreateWithResourcesForBothCallers(t *testing.T) {
	c := fake.NewClientBuilder().WithObjects(connectionObject("acme", "acme-github"), connectorObject(bothLimitable)).Build()
	var out bytes.Buffer
	o := options{connection: "acme-github", resources: []string{"shop"}, resourcesGiven: true, wait: await.Unset(await.DefaultTimeout)}
	if err := create(t.Context(), &out, c, nil, "acme", "acme-default", "shop", o); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "airo mcp install shop") || strings.Contains(out.String(), "Only") {
		t.Errorf("output:\n%s", &out)
	}
}

// A connector that can limit nobody refuses the resources before anything
// is created.
func TestCreateRefusesResourcesTheConnectorCannotLimit(t *testing.T) {
	for name, mcp := range map[string]map[string]any{"app without resources": appOnly, "people only": peopleOnly, "no MCP endpoint": nil} {
		c := fake.NewClientBuilder().WithObjects(connectionObject("acme", "acme-github"), connectorObject(mcp)).Build()
		var out bytes.Buffer
		o := options{connection: "acme-github", resources: []string{"shop"}, resourcesGiven: true, wait: await.Unset(await.DefaultTimeout)}
		err := create(t.Context(), &out, c, nil, "acme", "acme-default", "shop", o)
		if err == nil || !strings.Contains(err.Error(), "cannot limit an MCP to resources") {
			t.Errorf("%s: create = %v, want a refusal", name, err)
		}
		list := &unstructured.UnstructuredList{}
		list.SetGroupVersionKind(mcpGVK.GroupVersion().WithKind("MCPList"))
		if err := c.List(t.Context(), list); err != nil || len(list.Items) != 0 {
			t.Errorf("%s: %d MCPs created, %v", name, len(list.Items), err)
		}
	}
}

// A cluster that does not show the Connector decides by itself.
func TestCreateSendsResourcesWhereTheConnectorIsUnknown(t *testing.T) {
	c := fake.NewClientBuilder().WithObjects(connectionObject("acme", "acme-github")).Build()
	var out bytes.Buffer
	o := options{connection: "acme-github", resources: []string{"shop"}, resourcesGiven: true, wait: await.Unset(await.DefaultTimeout)}
	if err := create(t.Context(), &out, c, nil, "acme", "acme-default", "shop", o); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := unstructured.NestedStringSlice(createdSpec(t, c), "resources"); len(got) != 1 {
		t.Errorf("resources = %v", got)
	}
	if !strings.Contains(out.String(), "See who can use it with:") || strings.Contains(out.String(), "airo agent mcp add") {
		t.Errorf("output:\n%s", &out)
	}
}

func TestCreateSaysWhenOnlyPeopleCanUseIt(t *testing.T) {
	c := fake.NewClientBuilder().WithObjects(connectionObject("acme", "acme-github"), connectorObject(peopleOnly)).Build()
	var out bytes.Buffer
	o := options{connection: "acme-github", wait: await.Unset(await.DefaultTimeout)}
	if err := create(t.Context(), &out, c, nil, "acme", "acme-default", "shop", o); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Only people can use it, not the project's agents") {
		t.Errorf("output:\n%s", &out)
	}
}

// The wizard asks for the resources only where the connector can limit
// them, and names them as the connector does.
func TestWizardAsksForResources(t *testing.T) {
	ask := func(mcp map[string]any, answers string) (map[string]any, string) {
		c := fake.NewClientBuilder().WithObjects(connectionObject("acme", "acme-github"), connectorObject(mcp)).Build()
		var prompts, printed bytes.Buffer
		w := wizard.Plain(t.Context(), strings.NewReader(answers), &prompts)
		o := options{connection: "acme-github", toolsGiven: true, wait: await.Unset(20_000_000)}
		_ = create(t.Context(), &printed, c, w, "acme", "acme-default", "shop", o)
		return createdSpec(t, c), prompts.String()
	}
	spec, asked := ask(limitable, "shop, acme/web\n")
	if got, _, _ := unstructured.NestedStringSlice(spec, "resources"); strings.Join(got, ",") != "shop,acme/web" {
		t.Errorf("resources = %v, after asking %q", got, asked)
	}
	if !strings.Contains(asked, "Resources to limit the MCP to") || !strings.Contains(asked, "is for the project's agents only on this connection") {
		t.Errorf("asked %q", asked)
	}
	// A connector that limits both callers needs no note.
	if spec, asked := ask(bothLimitable, "shop\n"); spec["resources"] == nil || strings.Contains(asked, "only on this connection") {
		t.Errorf("a connector that limits both: %v, asked %q", spec["resources"], asked)
	}
	if spec, asked := ask(limitable, "\n"); spec["resources"] != nil {
		t.Errorf("an empty answer gave %v, after asking %q", spec["resources"], asked)
	}
	if spec, asked := ask(appOnly, "\n"); spec["resources"] != nil || strings.Contains(asked, "limit") {
		t.Errorf("a connector that cannot limit: %v, asked %q", spec["resources"], asked)
	}
}

func TestInstallAndLoginRefuseAnMCPForAgentsOnly(t *testing.T) {
	shop := callersOf(mcpObject("shop", true), false, true)
	shop.Object["spec"].(map[string]any)["resources"] = []any{"shop"}
	p := &people{}
	a := &agent{}
	s, _, _ := testSession(t, p, a, shop, callersOf(mcpObject("nobody", true), false, false))
	err := s.install(t.Context(), "shop")
	if err == nil || !strings.Contains(err.Error(), "its connector can limit only the project's agents to them") ||
		!strings.Contains(err.Error(), "airo agent mcp add shop --agent AGENT") {
		t.Errorf("install = %v", err)
	}
	if err := s.install(t.Context(), "nobody"); err == nil || !strings.Contains(err.Error(), "nobody can use it") {
		t.Errorf("install of an MCP nobody can use = %v", err)
	}
	if err := s.login(t.Context(), "shop"); err == nil || !strings.Contains(err.Error(), "mcp shop needs no account of yours") {
		t.Errorf("login = %v", err)
	}
	if len(p.calls) != 0 || len(a.calls) != 0 {
		t.Errorf("calls: identity provider %v, agent %v, want none", p.calls, a.calls)
	}
}

func TestRefSaysWhyAgentsCannotUseIt(t *testing.T) {
	c := fake.NewClientBuilder().WithObjects(
		callersOf(mcpObject("slack", true), true, false), mcpObject("github", true)).Build()
	refs, err := List(t.Context(), c, "acme-default")
	if err != nil || len(refs) != 2 {
		t.Fatal(refs, err)
	}
	if refs[0].Name != "github" || refs[0].NotForAgents != "" {
		t.Errorf("github: %+v", refs[0])
	}
	if !strings.Contains(refs[1].NotForAgents, "only people can use it") {
		t.Errorf("slack: %+v", refs[1])
	}
}
