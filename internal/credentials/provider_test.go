package credentials

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	m "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/airohq/airo-cli/internal/await"
)

func TestSetupInstructions(t *testing.T) {
	type obj = map[string]any
	audience := "acme-ai internal-id OpenAI https://api.openai.com/v1 nonce"
	status := obj{"conditions": []any{obj{"type": "Ready", "status": "False", "reason": "CredentialsRequired"}}}
	p := &unstructured.Unstructured{Object: obj{"status": status}}
	p.SetGroupVersionKind(ProviderKind)
	p.SetName("acme-ai")
	p.SetUID("internal-id")
	p.SetLabels(map[string]string{"airohq.dev/tenant": "acme"})
	status["audience"] = audience
	status["request"] = p.GetName()
	r := &unstructured.Unstructured{Object: obj{"spec": obj{"audience": audience}, "status": obj{"conditions": status["conditions"], "setup": obj{"url": "https://example.com/setup/acme-ai"}}}}
	r.SetGroupVersionKind(requests.GroupVersion().WithKind("CredentialRequest"))
	r.SetName(p.GetName())
	r.SetLabels(p.GetLabels())
	r.SetOwnerReferences([]m.OwnerReference{*m.NewControllerRef(p, ProviderKind)})
	d := fake.NewClientBuilder().WithObjects(p, r).Build()
	cmd := &cobra.Command{}
	cmd.SetContext(t.Context())
	var out bytes.Buffer
	cmd.SetErr(&out)
	cmd.SetOut(&out)
	if err := Setup(cmd, d, p, "acme", true, false, nil); err != nil {
		t.Fatal(err)
	}
	s := out.String()
	if strings.Contains(s, "internal-id") || strings.Contains(s, "nonce") || !strings.Contains(s, "OpenAI endpoint: https://api.openai.com/v1") || !strings.Contains(s, "https://example.com/setup/acme-ai") || !strings.HasSuffix(s, "\nairo provider setup acme-ai\n") {
		t.Fatal(s)
	}
	if err := Setup(cmd, d, p, "other", true, false, nil); err == nil {
		t.Fatal("wrong tenant")
	}
	status = p.Object["status"].(obj)
	status["secretVersion"] = "2"
	status["conditions"] = []any{obj{"type": "Ready", "status": "True", "reason": "Configured"}}
	status["models"] = []any{obj{"name": "example"}}
	d = fake.NewClientBuilder().WithObjects(p).Build()
	old := p.DeepCopy()
	_ = unstructured.SetNestedField(old.Object, "1", "status", "secretVersion")
	if err := waitForModels(t.Context(), &out, d, old, nil, await.For(time.Second)); err != nil || !strings.HasSuffix(out.String(), "airo modelconfig list\n") {
		t.Fatal(out.String(), err)
	}
}
