package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/airohq/airo-cli/internal/await"
	"github.com/airohq/airo-cli/internal/myaccount"
)

const (
	testURL      = "https://mcp.acme-platform.example.com/acme-default/github-issues"
	testAudience = "https://mcp.example.com/"
)

// mcpObject is an MCP as the cluster holds it: ready, with an address, or
// without a status.
func mcpObject(name string, ready bool, tools ...string) *unstructured.Unstructured {
	m := build("acme-default", name, "acme-github", tools, nil)
	if ready {
		m.Object["status"] = map[string]any{
			"url":                "https://mcp.acme-platform.example.com/acme-default/" + name,
			"audience":           testAudience,
			"credentialProvider": "github",
			"state":              "ACTIVE",
			"conditions":         []any{map[string]any{"type": "Ready", "status": "True", "reason": "Ready"}},
		}
	} else {
		m.Object["status"] = map[string]any{
			"conditions": []any{map[string]any{"type": "Ready", "status": "False", "reason": "NotReady", "message": "waiting for the connection"}},
		}
	}
	return m
}

func connectionObject(tenant, name string) *unstructured.Unstructured {
	c := &unstructured.Unstructured{}
	c.SetAPIVersion("airohq.dev/v1alpha1")
	c.SetKind("Connection")
	c.SetName(name)
	c.SetLabels(map[string]string{"airohq.dev/tenant": tenant})
	c.Object["spec"] = map[string]any{"connectorRef": map[string]any{"name": "github"}}
	return c
}

// people is the identity provider's linked accounts of one person.
type people struct {
	linked  []myaccount.Account
	err     error
	calls   []string
	linkErr error
}

func (p *people) Accounts(context.Context) ([]myaccount.Account, error) {
	p.calls = append(p.calls, "accounts")
	return p.linked, p.err
}

func (p *people) Link(_ context.Context, out io.Writer, connection string) error {
	p.calls = append(p.calls, "link "+connection)
	if p.linkErr != nil {
		return p.linkErr
	}
	fmt.Fprintln(out, "Open https://login.example.com/connect?ticket=t\nand approve the link in the browser.")
	p.linked = append(p.linked, myaccount.Account{ID: "ca_new", Connection: connection})
	return nil
}

func (p *people) Remove(_ context.Context, id string) error {
	p.calls = append(p.calls, "remove "+id)
	return nil
}

// agent is a local agent's configuration: the MCP servers by name.
type agent struct {
	missing bool
	servers map[string]string
	calls   []string
}

func (a *agent) Available() bool { return !a.missing }

func (a *agent) Add(_ context.Context, name, definition string) error {
	a.calls = append(a.calls, "add "+name)
	if _, exists := a.servers[name]; exists {
		return fmt.Errorf("MCP server %s already exists in user config", name)
	}
	if a.servers == nil {
		a.servers = map[string]string{}
	}
	a.servers[name] = definition
	return nil
}

func (a *agent) Remove(_ context.Context, name string) error {
	a.calls = append(a.calls, "remove "+name)
	delete(a.servers, name)
	return nil
}

// testSession is a session in project acme-default of the context acme,
// with a state file and an airo binary of the test's own.
func testSession(t *testing.T, p *people, a *agent, objs ...client.Object) (*session, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "airo", "mcp.json")
	oldPath, oldExe := statePath, executable
	statePath = func() (string, error) { return path, nil }
	executable = func() (string, error) { return "/opt/airo/bin/airo", nil }
	t.Cleanup(func() { statePath, executable = oldPath, oldExe })
	var out, errOut bytes.Buffer
	s := &session{
		c:       fake.NewClientBuilder().WithObjects(objs...).Build(),
		context: "acme", ns: "acme-default",
		agent: a, out: &out, errOut: &errOut,
	}
	if p != nil {
		s.accounts = p
	} else {
		s.accountsErr = errors.New("no sign-in")
	}
	return s, &out, &errOut
}

func stateOf(t *testing.T) *state {
	t.Helper()
	st, err := loadState()
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func TestCreate(t *testing.T) {
	c := fake.NewClientBuilder().WithObjects(connectionObject("acme", "acme-github"), connectionObject("other", "other-github")).Build()
	var out bytes.Buffer
	o := options{tools: []string{"list_issues", " get_issue "}, wait: await.Unset(await.DefaultTimeout)}
	if err := create(t.Context(), &out, c, nil, "acme", "acme-default", "github-issues", o); err != nil {
		t.Fatal(err)
	}
	got := &unstructured.Unstructured{}
	got.SetGroupVersionKind(mcpGVK)
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: "acme-default", Name: "github-issues"}, got); err != nil {
		t.Fatal(err)
	}
	if got.GetAPIVersion() != "mcp.airohq.dev/v1alpha1" || got.GetKind() != "MCP" {
		t.Errorf("created %s %s", got.GetAPIVersion(), got.GetKind())
	}
	spec, _ := json.Marshal(got.Object["spec"])
	if string(spec) != `{"connection":"acme-github","tools":["list_issues","get_issue"]}` {
		t.Errorf("spec = %s", spec)
	}
	want := "Created mcp acme-default/github-issues\n" +
		"  connection: acme-github\n" +
		"  tools:      list_issues, get_issue\n" +
		"Install it into Claude Code on this machine with:\n" +
		"airo mcp install github-issues\n"
	if out.String() != want {
		t.Errorf("output:\n%s\nwant:\n%s", &out, want)
	}

	// The same name again names the way out.
	err := create(t.Context(), io.Discard, c, nil, "acme", "acme-default", "github-issues", o)
	if err == nil || !strings.Contains(err.Error(), "`airo mcp delete github-issues`") {
		t.Errorf("create again = %v", err)
	}
}

// Without --tools the MCP names none, which allows every tool, and a named
// connection is not looked up: the cluster reports one that does not exist.
func TestCreateEveryToolOfANamedConnection(t *testing.T) {
	c := fake.NewClientBuilder().Build()
	var out bytes.Buffer
	if err := create(t.Context(), &out, c, nil, "acme", "acme-default", "github", options{connection: "acme-later"}); err != nil {
		t.Fatal(err)
	}
	got := &unstructured.Unstructured{}
	got.SetGroupVersionKind(mcpGVK)
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: "acme-default", Name: "github"}, got); err != nil {
		t.Fatal(err)
	}
	if spec, _ := json.Marshal(got.Object["spec"]); string(spec) != `{"connection":"acme-later"}` {
		t.Errorf("spec = %s", spec)
	}
	if !strings.Contains(out.String(), "  tools:      all\n") {
		t.Errorf("output: %s", &out)
	}
}

func TestList(t *testing.T) {
	p := &people{linked: []myaccount.Account{{ID: "ca_1", Connection: "github"}}}
	slack := mcpObject("slack-read", true)
	slack.Object["status"].(map[string]any)["credentialProvider"] = "slack"
	slack.Object["status"].(map[string]any)["callers"] = map[string]any{"people": true, "agents": false}
	// Limited to two repositories, so for agents only and without an address.
	shop := mcpObject("shop", true)
	shop.Object["spec"].(map[string]any)["resources"] = []any{"shop", "web"}
	shop.Object["status"].(map[string]any)["callers"] = map[string]any{"people": false, "agents": true}
	delete(shop.Object["status"].(map[string]any), "url")
	s, out, _ := testSession(t, p, &agent{},
		mcpObject("github-issues", true, "list_issues", "get_issue"), mcpObject("pending", false), slack, shop)
	st := stateOf(t)
	st.Installed = []installed{
		{Context: "acme", Project: "acme-default", Name: "github-issues", Added: true},
		// Installed for another account, and not in the agent now.
		{Context: "beta", Project: "acme-default", Name: "slack-read", Added: true},
		{Context: "acme", Project: "acme-default", Name: "pending"},
	}
	if err := st.save(); err != nil {
		t.Fatal(err)
	}
	if err := printList(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	// A cluster that says nothing about callers serves both.
	want := "NAME            CONNECTION    TOOLS   RESOURCES   CALLERS          READY   ACCOUNT      INSTALLED\n" +
		"github-issues   acme-github   2       all         people, agents   True    linked       yes\n" +
		"pending         acme-github   all     all         people, agents   False   unknown      no\n" +
		"shop            acme-github   all     2           agents           True    -            no\n" +
		"slack-read      acme-github   all     all         people           True    not linked   no\n"
	if out.String() != want {
		t.Errorf("list:\n%s\nwant:\n%s", out, want)
	}
	if len(p.calls) != 1 {
		t.Errorf("identity provider calls = %v, want one for the whole list", p.calls)
	}
}

// The list does not fail when the identity provider does.
func TestListWithoutTheIdentityProvider(t *testing.T) {
	for name, p := range map[string]*people{"failing": {err: errors.New("503")}, "no sign-in": nil} {
		t.Run(name, func(t *testing.T) {
			s, out, _ := testSession(t, p, &agent{}, mcpObject("github-issues", true))
			if err := printList(t.Context(), s); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out.String(), "github-issues   acme-github   all     all         people, agents   True    unknown   no\n") {
				t.Errorf("list:\n%s", out)
			}
		})
	}
}

func TestLoginAndLogout(t *testing.T) {
	p := &people{}
	s, out, _ := testSession(t, p, &agent{}, mcpObject("github-issues", true), mcpObject("pending", false))
	m, err := s.get(t.Context(), "github-issues")
	if err != nil {
		t.Fatal(err)
	}
	if already, err := s.link(t.Context(), m); err != nil || already {
		t.Fatalf("link = %t, %v", already, err)
	}
	if got := out.String(); !strings.HasPrefix(got, "Linking your github account for mcp github-issues.\n") || !strings.HasSuffix(got, "Linked.\n") {
		t.Errorf("output: %s", got)
	}
	// A second MCP of the same service is linked already.
	if already, err := s.link(t.Context(), m); err != nil || !already {
		t.Fatalf("link again = %t, %v; want already linked", already, err)
	}
	if got := strings.Join(p.calls, ", "); got != "accounts, link github, accounts" {
		t.Errorf("calls = %s", got)
	}

	// Logout removes that service's link, and no other.
	p.linked = append(p.linked, myaccount.Account{ID: "ca_slack", Connection: "slack"})
	p.calls = nil
	out.Reset()
	if err := s.unlink(t.Context(), "github-issues"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(p.calls, ", "); got != "accounts, remove ca_new" {
		t.Errorf("calls = %s", got)
	}
	if out.String() != "Removed the link to your github account.\n" {
		t.Errorf("output: %s", out)
	}
	p.linked = p.linked[1:]
	out.Reset()
	if err := s.unlink(t.Context(), "github-issues"); err != nil || out.String() != "Not linked: no github account to remove.\n" {
		t.Errorf("logout without a link = %v, %s", err, out)
	}

	// An MCP that is not ready does not say which service to link.
	pending, _ := s.get(t.Context(), "pending")
	if _, err := s.link(t.Context(), pending); err == nil || !strings.Contains(err.Error(), "`airo mcp describe pending`") {
		t.Errorf("link of an MCP that is not ready = %v", err)
	}
	if _, err := s.get(t.Context(), "missing"); err == nil || !strings.Contains(err.Error(), "`airo mcp list`") {
		t.Errorf("get of a missing MCP = %v", err)
	}
}

// Without a sign-in at the platform there is nobody to link an account to.
func TestLinkNeedsASignIn(t *testing.T) {
	s, _, _ := testSession(t, nil, &agent{}, mcpObject("github-issues", true))
	m, _ := s.get(t.Context(), "github-issues")
	if _, err := s.link(t.Context(), m); err == nil || !strings.Contains(err.Error(), "no sign-in") {
		t.Errorf("link = %v", err)
	}
}

func TestInstall(t *testing.T) {
	p, a := &people{}, &agent{}
	s, out, _ := testSession(t, p, a, mcpObject("github-issues", true), mcpObject("pending", false))
	if err := s.install(t.Context(), "github-issues"); err != nil {
		t.Fatal(err)
	}
	// The account was not linked, so the install links it first.
	if got := strings.Join(p.calls, ", "); got != "accounts, link github" {
		t.Errorf("identity provider calls = %s", got)
	}
	if !strings.HasSuffix(out.String(), "Linked.\nAdded \"github-issues\" to Claude Code.\n") {
		t.Errorf("output: %s", out)
	}
	var def map[string]string
	if err := json.Unmarshal([]byte(a.servers["github-issues"]), &def); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"type":          "http",
		"url":           testURL,
		"headersHelper": "/opt/airo/bin/airo mcp headers --context acme --audience " + testAudience,
	}
	if fmt.Sprint(def) != fmt.Sprint(want) {
		t.Errorf("definition = %v, want %v", def, want)
	}
	e := stateOf(t).find("acme", "acme-default", "github-issues")
	if e == nil || !e.Added || e.URL != testURL || e.Audience != testAudience {
		t.Errorf("state entry = %+v", e)
	}

	// Installing again replaces airo's own entry, and links nothing.
	p.calls, a.calls = nil, nil
	if err := s.install(t.Context(), "github-issues"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(p.calls, ", "); got != "accounts" {
		t.Errorf("identity provider calls on a second install = %s", got)
	}
	if got := strings.Join(a.calls, ", "); got != "remove github-issues, add github-issues" {
		t.Errorf("agent calls on a second install = %s", got)
	}
	if n := len(stateOf(t).Installed); n != 1 {
		t.Errorf("%d state entries after a second install, want 1", n)
	}

	// An MCP that is not ready is not installed.
	a.calls = nil
	err := s.install(t.Context(), "pending")
	if err == nil || !strings.Contains(err.Error(), "not ready: waiting for the connection") {
		t.Errorf("install of an MCP that is not ready = %v", err)
	}
	if len(a.calls) != 0 {
		t.Errorf("agent calls = %v, want none", a.calls)
	}
}

// An MCP server of the person's own under the same name stays as it is.
func TestInstallKeepsThePersonsOwnEntry(t *testing.T) {
	a := &agent{servers: map[string]string{"github-issues": `{"type":"http","url":"https://example.com/mine"}`}}
	p := &people{linked: []myaccount.Account{{ID: "ca_1", Connection: "github"}}}
	s, _, _ := testSession(t, p, a, mcpObject("github-issues", true))
	err := s.install(t.Context(), "github-issues")
	if err == nil || !strings.Contains(err.Error(), "`claude mcp remove --scope user github-issues`") {
		t.Fatalf("install = %v, want the way to remove one's own entry", err)
	}
	if got := strings.Join(a.calls, ", "); got != "add github-issues" {
		t.Errorf("agent calls = %s, want no remove", got)
	}
	if !strings.Contains(a.servers["github-issues"], "example.com/mine") {
		t.Errorf("the person's entry changed: %s", a.servers["github-issues"])
	}
	if n := len(stateOf(t).Installed); n != 0 {
		t.Errorf("%d state entries, want none", n)
	}
}

// Without Claude Code, the person gets the definition to add elsewhere.
func TestInstallWithoutTheAgent(t *testing.T) {
	p := &people{linked: []myaccount.Account{{ID: "ca_1", Connection: "github"}}}
	s, out, errOut := testSession(t, p, &agent{missing: true}, mcpObject("github-issues", true))
	if err := s.install(t.Context(), "github-issues"); err != nil {
		t.Fatal(err)
	}
	var def map[string]string
	if err := json.Unmarshal(out.Bytes(), &def); err != nil || def["url"] != testURL || def["headersHelper"] == "" {
		t.Errorf("stdout = %s (%v), want only the definition", out, err)
	}
	if !strings.Contains(errOut.String(), "Claude Code is not on this machine") {
		t.Errorf("stderr: %s", errOut)
	}
	if n := len(stateOf(t).Installed); n != 0 {
		t.Errorf("%d state entries, want none: airo added nothing", n)
	}
}

// An address that is not https would get the person's token in the clear.
func TestInstallRefusesPlainHTTP(t *testing.T) {
	m := mcpObject("github-issues", true)
	m.Object["status"].(map[string]any)["url"] = "http://mcp.example.com/acme-default/github-issues"
	a := &agent{}
	s, _, _ := testSession(t, &people{}, a, m)
	if err := s.install(t.Context(), "github-issues"); err == nil || !strings.Contains(err.Error(), "not https") {
		t.Errorf("install = %v", err)
	}
	if len(a.calls) != 0 {
		t.Errorf("agent calls = %v", a.calls)
	}
}

func TestUninstall(t *testing.T) {
	p := &people{linked: []myaccount.Account{{ID: "ca_1", Connection: "github"}}}
	a := &agent{servers: map[string]string{"mine": "{}"}}
	s, out, _ := testSession(t, p, a, mcpObject("github-issues", true))
	if err := s.install(t.Context(), "github-issues"); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	removed, err := s.uninstall(t.Context(), "github-issues")
	if err != nil || !removed {
		t.Fatalf("uninstall = %t, %v", removed, err)
	}
	if out.String() != "Removed \"github-issues\" from Claude Code.\n" {
		t.Errorf("output: %s", out)
	}
	if _, exists := a.servers["github-issues"]; exists || len(stateOf(t).Installed) != 0 {
		t.Errorf("servers = %v, state = %+v", a.servers, stateOf(t).Installed)
	}

	// What airo did not install is not airo's to remove.
	a.calls = nil
	if removed, err := s.uninstall(t.Context(), "mine"); err != nil || removed {
		t.Errorf("uninstall of the person's own entry = %t, %v", removed, err)
	}
	if len(a.calls) != 0 || a.servers["mine"] == "" {
		t.Errorf("agent calls = %v, servers = %v", a.calls, a.servers)
	}
}

// A switch of the account or the tenant removes the entries airo added for
// the others and adds those recorded for the new one.
func TestFollow(t *testing.T) {
	a := &agent{servers: map[string]string{"mine": "{}", "github-issues": "acme's"}}
	_, _, _ = testSession(t, nil, a)
	st := stateOf(t)
	st.Installed = []installed{
		{Context: "acme", Project: "acme-default", Name: "github-issues", URL: testURL, Audience: testAudience, Added: true},
		{Context: "beta", Project: "beta-default", Name: "github-issues", URL: "https://mcp.beta-platform.example.com/beta-default/github-issues", Audience: testAudience},
		{Context: "beta", Project: "beta-default", Name: "slack-read", URL: "https://mcp.beta-platform.example.com/beta-default/slack-read", Audience: testAudience, Kubeconfig: "/home/anna/my config"},
	}
	var notes bytes.Buffer
	if err := follow(t.Context(), &notes, st, a, "beta"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(a.calls, ", "); got != "remove github-issues, add github-issues, add slack-read" {
		t.Errorf("agent calls = %s", got)
	}
	if !strings.Contains(a.servers["github-issues"], "beta-platform") || !strings.Contains(a.servers["github-issues"], "--context beta ") {
		t.Errorf("github-issues = %s, want beta's", a.servers["github-issues"])
	}
	// A path with a space is quoted for the shell that runs the helper.
	if !strings.Contains(a.servers["slack-read"], `--kubeconfig '/home/anna/my config'`) {
		t.Errorf("slack-read = %s", a.servers["slack-read"])
	}
	if a.servers["mine"] != "{}" {
		t.Errorf("the person's own entry changed: %v", a.servers)
	}
	saved := stateOf(t)
	if saved.find("acme", "acme-default", "github-issues").Added || !saved.find("beta", "beta-default", "github-issues").Added || !saved.find("beta", "beta-default", "slack-read").Added {
		t.Errorf("state = %+v", saved.Installed)
	}

	// The same context again changes nothing, and asks the agent nothing.
	a.calls = nil
	if err := follow(t.Context(), &notes, saved, a, "beta"); err != nil || len(a.calls) != 0 {
		t.Errorf("follow again = %v, agent calls %v", err, a.calls)
	}

	// Signed out of every account: airo's entries leave, the others stay.
	if err := follow(t.Context(), &notes, saved, a, ""); err != nil {
		t.Fatal(err)
	}
	if len(a.servers) != 1 || a.servers["mine"] != "{}" {
		t.Errorf("servers = %v, want only the person's own", a.servers)
	}
}

// Without the agent on the machine, a switch leaves the state as it is.
func TestFollowWithoutTheAgent(t *testing.T) {
	a := &agent{missing: true}
	_, _, _ = testSession(t, nil, a)
	st := stateOf(t)
	st.Installed = []installed{{Context: "acme", Project: "acme-default", Name: "github-issues", Added: true}}
	if err := follow(t.Context(), io.Discard, st, a, "beta"); err != nil || len(a.calls) != 0 || !st.Installed[0].Added {
		t.Errorf("follow = %v, calls %v, state %+v", err, a.calls, st.Installed)
	}
}

func TestShellQuote(t *testing.T) {
	for word, want := range map[string]string{
		"/opt/airo/bin/airo":       "/opt/airo/bin/airo",
		"acme@anna@example.com":    "acme@anna@example.com",
		"https://mcp.example.com/": "https://mcp.example.com/",
		"my config":                "'my config'",
		"it's":                     `'it'\''s'`,
		"$(id)":                    "'$(id)'",
		"":                         "''",
	} {
		if got := shellQuote(word); got != want {
			t.Errorf("shellQuote(%q) = %s, want %s", word, got, want)
		}
	}
}
