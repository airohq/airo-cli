package agent

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/airohq/airo-cli/internal/wizard"
)

func formatted(item *unstructured.Unstructured, format string) *unstructured.Unstructured {
	key := modelFormat
	if item.GroupVersionKind() == harnessGVK {
		key = harnessFormats
	}
	a := item.GetAnnotations()
	if a == nil {
		a = map[string]string{}
	}
	a[key] = format
	item.SetAnnotations(a)
	return item
}

func TestRuntimeChoices(t *testing.T) {
	for _, tc := range []struct{ name, h, m, wantH, wantM string }{
		{"default", "", "gpt", "general", "gpt"},
		{"explicit harness", "special", "", "special", "opus"},
		{"no annotation", "custom", "gpt", "custom", "gpt"},
		{"blank annotation", "blank", "opus", "blank", "opus"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opus := formatted(model("opus"), "messages")
			opus.SetLabels(map[string]string{providerLabel: "one"})
			gpt := formatted(model("gpt"), "responses")
			gpt.SetLabels(map[string]string{providerLabel: "two"})
			c := fake.NewClientBuilder().WithObjects(formatted(marked(harness("general", "kagent"), harnesses.Marker), "messages, responses"), formatted(harness("special", "claude"), "messages"), harness("custom", "byo"), formatted(harness("blank", "byo"), " , "), opus, gpt).Build()
			if _, err := run(t, c, options{harness: tc.h, model: tc.m}); err != nil {
				t.Fatal(err)
			}
			s, _ := settingsOf(created(t, c))
			if s.harness != tc.wantH || s.model != tc.wantM {
				t.Fatal(s)
			}
		})
	}
}

func TestFormatWizard(t *testing.T) {
	c := fake.NewClientBuilder().WithObjects(formatted(harness("hidden", "claude"), "messages"), formatted(marked(harness("general", "kagent"), harnesses.Marker), "messages,responses"), harness("custom", "byo"), formatted(model("gpt"), "responses")).Build()
	var shown bytes.Buffer
	w := wizard.Plain(t.Context(), strings.NewReader("2\n"), &shown)
	h, _, err := chooseRuntime(t.Context(), c, "team", "", "gpt", w)
	if err != nil || h.GetName() != "custom" || strings.Contains(shown.String(), "hidden") || !strings.Contains(shown.String(), "general (kagent) (default)") {
		t.Fatalf("%v: %s", err, shown.String())
	}
}

func TestFormatMismatchBeforeSave(t *testing.T) {
	c := fake.NewClientBuilder().WithObjects(formatted(harness("special", "claude"), "messages"), formatted(harness("other", "codex"), "responses"), formatted(model("gpt"), "responses"), model("legacy")).Build()
	if _, err := run(t, c, options{harness: "special", model: "gpt"}); err == nil || !strings.Contains(err.Error(), "responses") {
		t.Fatal(err)
	}
	if _, err := run(t, c, options{model: "gpt"}); err != nil {
		t.Fatal(err)
	}
	if err := update(t.Context(), io.Discard, c, "team", "my-agent", changes{harness: ptr("special")}, nil, nil); err == nil || !strings.Contains(err.Error(), "responses") {
		t.Fatal(err)
	}
	s, _ := settingsOf(created(t, c))
	if s.harness != "other" {
		t.Fatal(s)
	}
	if err := ignoreNoStatus(update(t.Context(), io.Discard, c, "team", "my-agent", changes{harness: ptr("special"), model: ptr("legacy")}, nil, nil)); err != nil {
		t.Fatal(err)
	}
}
