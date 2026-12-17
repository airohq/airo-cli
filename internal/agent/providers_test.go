package agent

import (
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"testing"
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
