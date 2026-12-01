package connection

import (
	"bytes"
	"context"
	"strings"
	"sync/atomic"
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
	openBrowser = func(string) {}
}

// operator answers each read of a Connection with the status that
// statuses returns for the nth read, as connection-operator would write it.
func operator(statuses func(n int, conn *unstructured.Unstructured) map[string]any) client.WithWatch {
	var reads atomic.Int32
	return fake.NewClientBuilder().WithInterceptorFuncs(interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if err := c.Get(ctx, key, obj, opts...); err != nil {
				return err
			}
			conn := obj.(*unstructured.Unstructured)
			conn.Object["status"] = statuses(int(reads.Add(1)), conn)
			return nil
		},
	}).Build()
}

func ready(status, reason, message string) map[string]any {
	return map[string]any{"conditions": []any{map[string]any{
		"type": "Ready", "status": status, "reason": reason, "message": message,
	}}}
}

func installRequired(_ int, conn *unstructured.Unstructured) map[string]any {
	s := ready("False", "InstallRequired", "open the install link")
	s["install"] = map[string]any{"url": "https://connect.example/connections/" + conn.GetName() + "/install"}
	return s
}

func get(t *testing.T, c client.Client, name string) *unstructured.Unstructured {
	t.Helper()
	conn := &unstructured.Unstructured{}
	conn.SetGroupVersionKind(connectionGVK)
	if err := c.Get(t.Context(), client.ObjectKey{Name: name}, conn); err != nil {
		t.Fatal(err)
	}
	return conn
}

// A script names the connector, and the name defaults to the tenant's and
// the connector's. It prints the install link and ends.
func TestCreateInScript(t *testing.T) {
	c := operator(installRequired)
	var out bytes.Buffer
	if err := create(t.Context(), &out, c, nil, "acme", "", options{connector: "slack", slackWorkspace: "T012AB3C4"}); err != nil {
		t.Fatal(err)
	}
	conn := get(t, c, "acme-slack")
	if conn.GetLabels()[tenantLabel] != "acme" || conn.GetNamespace() != "" {
		t.Errorf("metadata = %v in %q, want the tenant label and no namespace", conn.GetLabels(), conn.GetNamespace())
	}
	connector, _, _ := unstructured.NestedString(conn.Object, "spec", "connector")
	team, _, _ := unstructured.NestedString(conn.Object, "spec", "slack", "teamID")
	if connector != "slack" || team != "T012AB3C4" {
		t.Errorf("spec = %v", conn.Object["spec"])
	}
	want := "Created connection acme-slack in tenant acme\n  connector: slack\n  install:   https://connect.example/connections/acme-slack/install\n"
	if out.String() != want {
		t.Errorf("output %q, want %q", &out, want)
	}
}

// The wizard asks for the connector and suggests the name, and waits for
// the install once the person opens the link.
func TestCreateWizard(t *testing.T) {
	c := operator(func(n int, conn *unstructured.Unstructured) map[string]any {
		if n < 3 {
			return installRequired(n, conn)
		}
		s := ready("True", "Installed", "connected")
		s["account"] = map[string]any{"id": "T1", "name": "Acme"}
		return s
	})
	var opened string
	openBrowser = func(url string) { opened = url }
	defer func() { openBrowser = func(string) {} }()
	var out, prompts bytes.Buffer
	// The first connector, the suggested name, and yes to opening the link.
	w := wizard.Plain(t.Context(), strings.NewReader("1\n\ny\n"), &prompts)
	if err := create(t.Context(), &out, c, w, "acme", "", options{}); err != nil {
		t.Fatalf("%v; prompts %q", err, &prompts)
	}
	get(t, c, "acme-slack")
	if opened != "https://connect.example/connections/acme-slack/install" {
		t.Errorf("opened %q", opened)
	}
	for _, want := range []string{"Choose a connector", "slack (a Slack workspace", "other (enter", "? Name [acme-slack]", "Open the install link"} {
		if !strings.Contains(prompts.String(), want) {
			t.Errorf("prompts %q do not ask %q", &prompts, want)
		}
	}
	if !strings.HasSuffix(out.String(), "  ready\n  account:   Acme\n") {
		t.Errorf("output %q", &out)
	}
}

// A name that is not the tenant's is asked again, and another connector
// can be named.
func TestCreateWizardOtherConnectorAndName(t *testing.T) {
	c := operator(func(int, *unstructured.Unstructured) map[string]any {
		s := ready("False", "InstallRequired", "the token Secret is missing")
		s["webhook"] = map[string]any{"url": "https://connect.example/hooks/acme-ci"}
		return s
	})
	var out, prompts bytes.Buffer
	// Enter takes the name with the prefix it lacked.
	w := wizard.Plain(t.Context(), strings.NewReader("3\nwebhooks\nci\n\n"), &prompts)
	if err := create(t.Context(), &out, c, w, "acme", "", options{}); err != nil {
		t.Fatalf("%v; prompts %q", err, &prompts)
	}
	conn := get(t, c, "acme-ci")
	if connector, _, _ := unstructured.NestedString(conn.Object, "spec", "connector"); connector != "webhooks" {
		t.Errorf("connector %q", connector)
	}
	if !strings.Contains(prompts.String(), "starts with its tenant's name") {
		t.Errorf("prompts %q do not explain the name", &prompts)
	}
	if !strings.Contains(out.String(), "  webhook:   https://connect.example/hooks/acme-ci\n  waiting:   the token Secret is missing\n") {
		t.Errorf("output %q", &out)
	}
}

// A connector the operator does not have makes a Connection of no use, as
// the connector cannot change: airo deletes it and passes on the
// operator's list.
func TestCreateUnknownConnectorDeletes(t *testing.T) {
	c := operator(func(int, *unstructured.Unstructured) map[string]any {
		return ready("False", reasonUnknownConnector, "no connector slak: the connectors are cloudevents, slack")
	})
	err := create(t.Context(), &bytes.Buffer{}, c, nil, "acme", "acme-slak", options{connector: "slak"})
	if err == nil || !strings.Contains(err.Error(), "airo deleted it: no connector slak: the connectors are cloudevents, slack") {
		t.Fatalf("err = %v", err)
	}
	conn := &unstructured.Unstructured{}
	conn.SetGroupVersionKind(connectionGVK)
	if err := c.Get(t.Context(), client.ObjectKey{Name: "acme-slak"}, conn); !apierrors.IsNotFound(err) {
		t.Fatalf("the Connection stays: %v", err)
	}
}

func TestCreateExisting(t *testing.T) {
	existing := build("acme", "acme-slack", options{connector: "slack"})
	c := fake.NewClientBuilder().WithObjects(existing).Build()
	err := create(t.Context(), &bytes.Buffer{}, c, nil, "acme", "acme-slack", options{connector: "slack"})
	if err == nil || !strings.Contains(err.Error(), "airo connection delete acme-slack") {
		t.Fatalf("err = %v", err)
	}
}

func TestSlackWorkspaceOnlyForSlack(t *testing.T) {
	err := create(t.Context(), &bytes.Buffer{}, fake.NewClientBuilder().Build(), nil, "acme", "", options{connector: "cloudevents", slackWorkspace: "T1"})
	if err == nil || !strings.Contains(err.Error(), "--slack-workspace is for the slack connector") {
		t.Fatalf("err = %v", err)
	}
}

// An install that ends in a state waiting does not change stops the wait.
func TestWaitInstalledStopsOnDuplicate(t *testing.T) {
	c := operator(func(n int, conn *unstructured.Unstructured) map[string]any {
		if n < 2 {
			return installRequired(n, conn)
		}
		return ready("False", reasonDuplicate, "acme-other has this workspace")
	})
	conn := build("acme", "acme-slack", options{connector: "slack"})
	if err := c.Create(t.Context(), conn); err != nil {
		t.Fatal(err)
	}
	_, err := waitInstalled(t.Context(), c, conn)
	if err == nil || !strings.Contains(err.Error(), "acme-other has this workspace") {
		t.Fatalf("err = %v", err)
	}
}

func TestCheckName(t *testing.T) {
	if err := checkName("acme", "acme-slack"); err != nil {
		t.Error(err)
	}
	for _, name := range []string{"", "slack", "acme", "acmeslack"} {
		if err := checkName("acme", name); err == nil {
			t.Errorf("checkName(%q) accepted it", name)
		}
	}
}
