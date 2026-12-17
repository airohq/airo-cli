package agent

import (
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestChooseModel(t *testing.T) {
	var items []unstructured.Unstructured
	for _, name := range []string{"a-one", "a-default", "b-only"} {
		o := unstructured.Unstructured{}
		o.SetName(name)
		o.SetLabels(map[string]string{providerLabel: name[:1]})
		if name == "a-default" {
			o.SetAnnotations(map[string]string{"models.airohq.dev/alias": "default"})
		}
		items = append(items, o)
	}
	if _, err := chooseModel(items, "project", "", nil); err == nil {
		t.Fatal("ambiguous provider")
	}
	for _, tt := range []struct {
		name, want string
		count      int
	}{{"", "a-default", 2}, {"a-one", "a-one", 3}} {
		o, err := chooseModel(items[:tt.count], "project", tt.name, nil)
		if err != nil || o.GetName() != tt.want {
			t.Fatal(o, err)
		}
	}
	o, err := chooseModel(items, "project", "", func(noun string, opts []string) (string, error) {
		if noun != "provider" {
			t.Fatal(noun)
		}
		return "b", nil
	})
	if err != nil || o.GetName() != "b-only" {
		t.Fatal(o, err)
	}
}

func TestProviderTypes(t *testing.T) {
	for _, test := range []struct {
		kind, base string
		valid      bool
	}{
		{"OpenAI", "", true}, {"Anthropic", "", true}, {"Jev", "", true},
		{"Jev", "https://example.com", false}, {"OpenAI", "https://example.com", false},
		{"OpenAICompatible", "", false}, {"OpenAICompatible", "http://example.com", false},
		{"OpenAICompatible", "https://example.com/v1", true},
	} {
		if (validateProvider(test.kind, test.base) == nil) != test.valid {
			t.Error(test)
		}
	}
}
