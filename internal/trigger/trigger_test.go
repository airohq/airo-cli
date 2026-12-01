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

func slackConnection(tenant, name string) *unstructured.Unstructured {
	c := object("airohq.dev/v1alpha1", "Connection", "", name)
	c.SetLabels(map[string]string{"airohq.dev/tenant": tenant})
	c.Object["spec"] = map[string]any{"connector": "slack"}
	c.Object["status"] = map[string]any{
		"account":    map[string]any{"name": "Acme"},
		"reply":      map[string]any{"modes": []any{"channel", "thread"}, "default": "thread"},
		"conditions": []any{map[string]any{"type": "Ready", "status": "True", "reason": "Installed"}},
	}
	return c
}

func agentObject(name string) *unstructured.Unstructured {
	return object("api.kagent.dev/v1alpha3", "Agent", "acme-web", name)
}

// cluster holds the objects, and answers each read of a Trigger with the
// Ready condition the router would write.
func cluster(ready map[string]any, objs ...client.Object) client.WithWatch {
	return fake.NewClientBuilder().WithObjects(objs...).WithInterceptorFuncs(interceptor.Funcs{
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
// agent, and makes a Trigger for each kind of event the connector offers.
func TestCreateInScript(t *testing.T) {
	c := cluster(readyTrue, slackConnection("acme", "acme-slack"), slackConnection("other", "other-slack"), agentObject("assistant"))
	var out bytes.Buffer
	if err := create(t.Context(), &out, c, nil, "acme", "acme-web", "", options{}); err != nil {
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
	for _, want := range []string{
		"Created trigger acme-web/assistant-slack-mention: mentions in channels\n",
		"  connection: acme-slack\n  agent:      assistant\n  ready\n",
		"/invite",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output %q lacks %q", &out, want)
		}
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
	answers := "2\n2\ny\nn\nn\n2\n\n"
	w := wizard.Plain(t.Context(), strings.NewReader(answers), &prompts)
	if err := create(t.Context(), &out, c, w, "acme", "acme-web", "", options{}); err != nil {
		t.Fatalf("%v; prompts %q", err, &prompts)
	}
	spec := trigger(t, c, "helper-support")
	if spec["connectionRef"].(map[string]any)["name"] != "acme-support" || spec["reply"].(map[string]any)["mode"] != "channel" {
		t.Errorf("spec = %v", spec)
	}
	for _, want := range []string{"acme-slack (slack, Acme)", "Answer mentions", "Follow the rest", "Answer direct messages", "thread (default)", "none (the agent answers nowhere)", "? Name [helper-support]"} {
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
	if err == nil || !strings.Contains(err.Error(), "tenant acme has 2 connections and no default, name one with --connection: acme-slack (slack, Acme), acme-support (slack, Acme)") {
		t.Fatalf("err = %v", err)
	}
}

func TestCreateRefusesUnofferedEventsAndReply(t *testing.T) {
	c := cluster(readyTrue, slackConnection("acme", "acme-slack"), agentObject("assistant"))
	for o, want := range map[*options]string{
		{on: []string{"push"}}:   "offers mention, thread, dm, all, or --filter",
		{reply: "email"}:         "replies to thread, channel, or none",
		{on: []string{"thread"}}: "",
	} {
		err := create(t.Context(), &bytes.Buffer{}, c, nil, "acme", "acme-web", "x-"+strings.Join(o.on, ""), *o)
		if (want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), want)) {
			t.Errorf("%+v: err = %v, want %q", *o, err, want)
		}
	}
}

// A Trigger that waits for its Connection stays, and says why.
func TestCreateWaitingForConnection(t *testing.T) {
	waiting := map[string]any{"type": "Ready", "status": "False", "reason": "ConnectionNotReady", "message": "connection acme-slack is not ready: InstallRequired"}
	c := cluster(waiting, slackConnection("acme", "acme-slack"), agentObject("assistant"))
	var out bytes.Buffer
	if err := create(t.Context(), &out, c, nil, "acme", "acme-web", "a", options{on: []string{"mention"}}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "  waiting:    connection acme-slack is not ready: InstallRequired\n") {
		t.Errorf("output %q", &out)
	}
	trigger(t, c, "a")
}

// A Trigger the router refuses is deleted with the others the command made.
func TestCreateRefusedDeletesAll(t *testing.T) {
	invalid := map[string]any{"type": "Ready", "status": "False", "reason": "InvalidExpression", "message": "filter: undeclared reference to 'evnt'"}
	c := cluster(invalid, slackConnection("acme", "acme-slack"), agentObject("assistant"))
	err := create(t.Context(), &bytes.Buffer{}, c, nil, "acme", "acme-web", "a", options{on: []string{"mention", "thread"}})
	if err == nil || !strings.Contains(err.Error(), "airo deleted the triggers it created: filter: undeclared reference") {
		t.Fatalf("err = %v", err)
	}
	for _, name := range []string{"a-mention", "a-thread"} {
		tr := object("triggers.airohq.dev/v1alpha1", "Trigger", "acme-web", name)
		if err := c.Get(t.Context(), client.ObjectKeyFromObject(tr), tr); !apierrors.IsNotFound(err) {
			t.Errorf("%s stays: %v", name, err)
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
