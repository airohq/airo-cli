package trigger

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/airohq/airo-cli/internal/await"
	"github.com/airohq/airo-cli/internal/condition"
	"github.com/airohq/airo-cli/internal/wizard"
)

func init() {
	condition.Interval = time.Millisecond
}

func object(apiVersion, kind, ns, name string) *unstructured.Unstructured {
	u := &unstructured.Unstructured{}
	u.SetAPIVersion(apiVersion)
	u.SetKind(kind)
	u.SetNamespace(ns)
	u.SetName(name)
	return u
}

func preset(name, description, filter, message, create string) map[string]any {
	trigger := map[string]any{}
	if filter != "" {
		trigger["filter"] = filter
	}
	if message != "" {
		trigger["message"] = message
	}
	if create != "" {
		trigger["session"] = map[string]any{"create": create}
	}
	return map[string]any{"name": name, "description": description, "trigger": trigger}
}

// connector is a Connector with the presets connection-operator publishes.
func connector(name string, presets ...map[string]any) *unstructured.Unstructured {
	c := object("airohq.dev/v1alpha1", "Connector", "", name)
	c.Object["spec"] = map[string]any{"type": name}
	var ps []any
	for _, p := range presets {
		ps = append(ps, p)
	}
	c.Object["status"] = map[string]any{"presets": ps}
	return c
}

// slackConnector has Slack's presets as connection-operator publishes them.
func slackConnector() *unstructured.Unstructured {
	return connector("slack",
		preset("mention", "Mentions of the app in channels, by people", `event.type == "app_mention" && event.senderkind == "human"`, "event.data.event.text", ""),
		preset("thread", "The rest of a thread after a mention, by people", `event.type == "message" && event.data.event.channel_type != "im"`, `"In the thread: " + event.data.event.text`, "Never"),
		preset("dm", "Direct messages to the app, by people", `event.type == "message" && event.data.event.channel_type == "im"`, "event.data.event.text", ""),
		preset("all", "Every event, from people and other bots", "", "event.data.event.text", ""),
	)
}

func connectionOf(tenant, name, connector string) *unstructured.Unstructured {
	c := object("airohq.dev/v1alpha1", "Connection", "", name)
	c.SetLabels(map[string]string{"airohq.dev/tenant": tenant})
	c.Object["spec"] = map[string]any{"connectorRef": map[string]any{"name": connector}}
	c.Object["status"] = map[string]any{
		"account":    map[string]any{"name": "Acme"},
		"reply":      map[string]any{"modes": []any{"channel", "thread"}, "default": "thread"},
		"conditions": []any{map[string]any{"type": "Ready", "status": "True", "reason": "Installed"}},
	}
	return c
}

func slackConnection(tenant, name string) *unstructured.Unstructured {
	return connectionOf(tenant, name, "slack")
}

func agentObject(name string) *unstructured.Unstructured {
	return object("api.kagent.dev/v1alpha3", "Agent", "acme-web", name)
}

// cluster holds the objects, and answers each read of a Trigger with the
// Ready condition the router would write.
func cluster(ready map[string]any, objs ...client.Object) client.WithWatch {
	return fake.NewClientBuilder().WithObjects(append(objs, slackConnector())...).WithInterceptorFuncs(interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if err := c.Get(ctx, key, obj, opts...); err != nil {
				return err
			}
			if u, ok := obj.(*unstructured.Unstructured); ok && u.GetKind() == "Trigger" {
				u.Object["status"] = map[string]any{"conditions": []any{ready}}
			}
			return nil
		},
	}).Build()
}

var readyTrue = map[string]any{"type": "Ready", "status": "True", "reason": "Ready"}

func trigger(t *testing.T, c client.Client, name string) map[string]any {
	t.Helper()
	tr := object("triggers.airohq.dev/v1alpha1", "Trigger", "acme-web", name)
	if err := c.Get(t.Context(), client.ObjectKeyFromObject(tr), tr); err != nil {
		t.Fatal(err)
	}
	return tr.Object["spec"].(map[string]any)
}

// A script takes the tenant's only Connection and the project's only
// agent, and makes a Trigger for each preset of --on.
func TestCreateInScript(t *testing.T) {
	c := cluster(readyTrue, slackConnection("acme", "acme-slack"), slackConnection("other", "other-slack"), agentObject("assistant"))
	var out bytes.Buffer
	if err := create(t.Context(), &out, c, nil, "acme", "acme-web", "", options{on: []string{"mention", "thread", "dm"}}); err != nil {
		t.Fatal(err)
	}
	mention := trigger(t, c, "assistant-slack-mention")
	if mention["connectionRef"].(map[string]any)["name"] != "acme-slack" ||
		mention["target"].(map[string]any)["agentRef"].(map[string]any)["name"] != "assistant" ||
		!strings.Contains(mention["filter"].(string), "app_mention") || mention["session"] != nil || mention["reply"] != nil {
		t.Errorf("mention spec = %v", mention)
	}
	thread := trigger(t, c, "assistant-slack-thread")
	if thread["session"].(map[string]any)["create"] != "Never" {
		t.Errorf("thread spec = %v, want session.create Never", thread)
	}
	if dm := trigger(t, c, "assistant-slack-dm"); !strings.Contains(dm["filter"].(string), `== "im"`) {
		t.Errorf("dm spec = %v", dm)
	}
	want := "Created trigger acme-web/assistant-slack-mention: mentions of the app in channels, by people\n" +
		"Created trigger acme-web/assistant-slack-thread: the rest of a thread after a mention, by people\n" +
		"Created trigger acme-web/assistant-slack-dm: direct messages to the app, by people\n" +
		"  connection: acme-slack\n  agent:      assistant\n"
	if out.String() != want {
		t.Errorf("output %q, want %q", &out, want)
	}
}

// A script chooses the events itself: airo takes none by default.
func TestCreateInScriptNeedsEvents(t *testing.T) {
	c := cluster(readyTrue, slackConnection("acme", "acme-slack"), agentObject("assistant"))
	err := create(t.Context(), &bytes.Buffer{}, c, nil, "acme", "acme-web", "", options{})
	if err == nil || err.Error() != "choose the events with `--on`: connector slack of connection acme-slack offers mention, thread, dm, all, or use `--filter`" {
		t.Fatalf("err = %v", err)
	}
}

// The wizard asks for each choice, and one kind of event gives a Trigger
// named NAME.
func TestCreateWizard(t *testing.T) {
	c := cluster(readyTrue, slackConnection("acme", "acme-slack"), slackConnection("acme", "acme-support"),
		agentObject("assistant"), agentObject("helper"))
	var out, prompts bytes.Buffer
	// Connection 2 (acme-support), agent 2 (helper), mentions only, the
	// reply mode channel, and the suggested name.
	answers := "2\n2\n1\n2\n\n"
	w := wizard.Plain(t.Context(), strings.NewReader(answers), &prompts)
	if err := create(t.Context(), &out, c, w, "acme", "acme-web", "", options{}); err != nil {
		t.Fatalf("%v; prompts %q", err, &prompts)
	}
	spec := trigger(t, c, "helper-support")
	if spec["connectionRef"].(map[string]any)["name"] != "acme-support" || spec["reply"].(map[string]any)["mode"] != "channel" {
		t.Errorf("spec = %v", spec)
	}
	for _, want := range []string{"acme-slack (slack, Acme)", "? Events to send to the agent\n  1. mention (Mentions of the app in channels, by people)\n  2. thread (The rest", "5. Write a custom filter", "? Events to send to the agent › mention\n", "thread (default)", "none (the agent answers nowhere)", "? Name [helper-support]"} {
		if !strings.Contains(prompts.String(), want) {
			t.Errorf("prompts %q lack %q", &prompts, want)
		}
	}
}

func TestCreateFlags(t *testing.T) {
	c := cluster(readyTrue, slackConnection("acme", "acme-slack"), slackConnection("acme", "acme-support"),
		agentObject("assistant"), agentObject("helper"))
	o := options{connection: "acme-slack", agent: "helper", on: []string{"dm"}, reply: "none"}
	if err := create(t.Context(), &bytes.Buffer{}, c, nil, "acme", "acme-web", "helper-dms", o); err != nil {
		t.Fatal(err)
	}
	if spec := trigger(t, c, "helper-dms"); spec["reply"].(map[string]any)["mode"] != "none" {
		t.Errorf("spec = %v", spec)
	}
}

func TestCreateCustomFilter(t *testing.T) {
	c := cluster(readyTrue, slackConnection("acme", "acme-slack"), agentObject("assistant"))
	o := options{filter: `event.type == "reaction_added"`, message: `"A reaction"`}
	if err := create(t.Context(), &bytes.Buffer{}, c, nil, "acme", "acme-web", "reactions", o); err != nil {
		t.Fatal(err)
	}
	if spec := trigger(t, c, "reactions"); spec["filter"] != o.filter || spec["message"] != o.message {
		t.Errorf("spec = %v", spec)
	}
}

// Without a script's answer, the command names the choices.
func TestCreateInScriptNeedsAChoice(t *testing.T) {
	c := cluster(readyTrue, slackConnection("acme", "acme-slack"), slackConnection("acme", "acme-support"), agentObject("assistant"))
	err := create(t.Context(), &bytes.Buffer{}, c, nil, "acme", "acme-web", "", options{})
	if err == nil || !strings.Contains(err.Error(), "tenant acme has 2 connections and no default, name one with `--connection`: acme-slack (slack, Acme), acme-support (slack, Acme)") {
		t.Fatalf("err = %v", err)
	}
}

func TestCreateRefusesUnofferedEventsAndReply(t *testing.T) {
	c := cluster(readyTrue, slackConnection("acme", "acme-slack"), agentObject("assistant"))
	for o, want := range map[*options]string{
		{on: []string{"push"}}:               "`--on push`: connector slack of connection acme-slack offers mention, thread, dm, all, or use `--filter`",
		{on: []string{"dm"}, reply: "email"}: "replies to thread, channel, or none",
		{on: []string{"thread"}}:             "",
	} {
		err := create(t.Context(), &bytes.Buffer{}, c, nil, "acme", "acme-web", "x-"+strings.Join(o.on, ""), *o)
		if (want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), want)) {
			t.Errorf("%+v: err = %v, want %q", *o, err, want)
		}
	}
}

// An existing Trigger fails the command, and removes what it made first.
func TestCreateExistingCleansUp(t *testing.T) {
	existing := object("triggers.airohq.dev/v1alpha1", "Trigger", "acme-web", "a-thread")
	c := cluster(readyTrue, slackConnection("acme", "acme-slack"), agentObject("assistant"), existing)
	err := create(t.Context(), &bytes.Buffer{}, c, nil, "acme", "acme-web", "a", options{on: []string{"mention", "thread"}})
	if err == nil || !strings.Contains(err.Error(), "airo trigger delete a-thread") {
		t.Fatalf("err = %v", err)
	}
	tr := object("triggers.airohq.dev/v1alpha1", "Trigger", "acme-web", "a-mention")
	if err := c.Get(t.Context(), client.ObjectKeyFromObject(tr), tr); !apierrors.IsNotFound(err) {
		t.Errorf("a-mention stays: %v", err)
	}
}

// Any connector's presets work with --on, and a connector without presets
// needs --filter.
func TestCreatePresetsOfOtherConnectors(t *testing.T) {
	ci := connector("cloudevents", preset("all", "Every event, with the event as JSON as the message", "", "", ""))
	hooks := connector("hooks")
	c := cluster(readyTrue, ci, hooks, connectionOf("acme", "acme-ci", "cloudevents"), connectionOf("acme", "acme-hooks", "hooks"), agentObject("fixer"))
	var out bytes.Buffer
	if err := create(t.Context(), &out, c, nil, "acme", "acme-web", "", options{connection: "acme-ci", on: []string{"all"}}); err != nil {
		t.Fatal(err)
	}
	if spec := trigger(t, c, "fixer-ci"); spec["filter"] != nil || spec["message"] != nil {
		t.Errorf("spec = %v", spec)
	}
	if !strings.Contains(out.String(), "Created trigger acme-web/fixer-ci: every event, with the event as JSON as the message\n") {
		t.Errorf("output %q", &out)
	}
	err := create(t.Context(), &bytes.Buffer{}, c, nil, "acme", "acme-web", "", options{connection: "acme-hooks"})
	if err == nil || err.Error() != "choose the events with `--on`: connector hooks of connection acme-hooks offers no presets, or use `--filter`" {
		t.Fatalf("err = %v", err)
	}
	gone := connectionOf("acme", "acme-gone", "gone")
	err = create(t.Context(), &bytes.Buffer{}, cluster(readyTrue, gone, agentObject("fixer")), nil, "acme", "acme-web", "", options{})
	if err == nil || err.Error() != "connection acme-gone uses connector gone, which the cluster does not have" {
		t.Fatalf("err = %v", err)
	}
}

// Writing a custom filter in the wizard takes it in place of presets, and
// an empty filter goes back to the presets.
func TestCreateWizardOwnFilter(t *testing.T) {
	c := cluster(readyTrue, slackConnection("acme", "acme-slack"), agentObject("assistant"))
	var prompts bytes.Buffer
	// A custom filter left empty, presets with a custom filter, which the
	// wizard refuses, a custom filter, and the default reply mode.
	answers := "5\n\n1,5\n5\n" + `event.type == "reaction_added"` + "\n\n"
	w := wizard.Plain(t.Context(), strings.NewReader(answers), &prompts)
	o := options{connection: "acme-slack", agent: "assistant"}
	if err := create(t.Context(), &bytes.Buffer{}, c, w, "acme", "acme-web", "reactions", o); err != nil {
		t.Fatalf("%v; prompts %q", err, &prompts)
	}
	if spec := trigger(t, c, "reactions"); spec["filter"] != `event.type == "reaction_added"` {
		t.Errorf("spec = %v", spec)
	}
	if !strings.Contains(prompts.String(), "Choose 5 alone, or only the others.") {
		t.Errorf("prompts %q", &prompts)
	}
}

// --wait waits until each Trigger is ready.
func TestCreateWaits(t *testing.T) {
	c := cluster(readyTrue, slackConnection("acme", "acme-slack"), agentObject("assistant"))
	var out bytes.Buffer
	o := options{on: []string{"mention", "dm"}, wait: await.For(time.Second)}
	if err := create(t.Context(), &out, c, nil, "acme", "acme-web", "a", o); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(out.String(), "  agent:      assistant\n  ✓ ready\n") {
		t.Errorf("output %q", &out)
	}
}

// A refused Trigger fails the wait, and stays: the cluster reports it.
func TestCreateWaitRefused(t *testing.T) {
	invalid := map[string]any{"type": "Ready", "status": "False", "reason": "InvalidExpression", "message": "filter: undeclared reference to 'evnt'"}
	c := cluster(invalid, slackConnection("acme", "acme-slack"), agentObject("assistant"))
	o := options{filter: "evnt.type == 1", wait: await.For(time.Second)}
	err := create(t.Context(), &bytes.Buffer{}, c, nil, "acme", "acme-web", "a", o)
	if err == nil || err.Error() != "trigger acme-web/a cannot become ready: filter: undeclared reference to 'evnt'. It stays: see why with `airo trigger describe a`" {
		t.Fatalf("err = %v", err)
	}
	trigger(t, c, "a")
}

// The wizard waits by default, and stops at what a person has to do, such
// as installing the app; a script with --wait waits on, and times out.
func TestCreateWaitBlocked(t *testing.T) {
	waiting := map[string]any{"type": "Ready", "status": "False", "reason": "ConnectionNotReady", "message": "connection acme-slack is not ready: InstallRequired"}
	c := cluster(waiting, slackConnection("acme", "acme-slack"), agentObject("assistant"))
	var out bytes.Buffer
	w := wizard.Plain(t.Context(), strings.NewReader("\n"), &bytes.Buffer{})
	o := options{connection: "acme-slack", agent: "assistant", on: []string{"mention"}, wait: await.Unset(time.Second)}
	if err := create(t.Context(), &out, c, w, "acme", "acme-web", "a", o); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(out.String(), "  ! not ready: connection acme-slack is not ready: InstallRequired\n") {
		t.Errorf("output %q", &out)
	}
	o = options{on: []string{"mention"}, wait: await.For(20 * time.Millisecond)}
	err := create(t.Context(), &bytes.Buffer{}, c, nil, "acme", "acme-web", "b", o)
	if err == nil || !strings.Contains(err.Error(), "trigger acme-web/b is not ready after 20ms: connection acme-slack is not ready") {
		t.Fatalf("err = %v", err)
	}
}
