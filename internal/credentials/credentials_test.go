package credentials

import (
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"strings"
	"testing"
)

func TestSubmission(t *testing.T) {
	r := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{"fields": []any{map[string]any{"name": "key"}}}}}
	r.SetName("acme-test")
	r.SetUID("id")
	r.SetResourceVersion("2")
	for _, in := range []string{`{"key":"sample"}`, `{"extra":"sample"}`, `{"key":""}`, `{"key":"sample","extra":"sample"}`} {
		var out strings.Builder
		obj, err := submission(r, strings.NewReader(in), &out, true)
		if (err == nil) != (in == `{"key":"sample"}`) || out.Len() != 0 {
			t.Fatal("unexpected response")
		}
		if err == nil {
			if uid, _, _ := unstructured.NestedString(obj.Object, "spec", "requestRef", "uid"); uid != "id" {
				t.Fatal("missing UID")
			}
		}
	}
}
