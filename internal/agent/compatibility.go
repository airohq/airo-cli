package agent

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/airohq/airo-cli/internal/choice"
	"github.com/airohq/airo-cli/internal/ui"
	"github.com/airohq/airo-cli/internal/wizard"
)

const (
	modelFormat    = "models.airohq.dev/api-format"
	harnessFormats = "models.airohq.dev/api-formats"
)

func modelValidation(m *unstructured.Unstructured) error {
	conditions, _, _ := unstructured.NestedSlice(m.Object, "status", "conditions")
	var accepted, resolved bool
	for _, item := range conditions {
		c, _ := item.(map[string]any)
		if c["type"] != "Accepted" && c["type"] != "ResolvedRefs" {
			continue
		}
		if c["observedGeneration"] != m.GetGeneration() {
			continue
		}
		if c["status"] == "False" {
			why, _ := c["message"].(string)
			if why == "" {
				why, _ = c["reason"].(string)
			}
			return fmt.Errorf("model %s has %s=False: %s", m.GetName(), c["type"], ui.Text(why))
		}
		if c["status"] == "True" {
			if c["type"] == "Accepted" {
				accepted = true
			} else {
				resolved = true
			}
		}
	}
	if !accepted || !resolved {
		return fmt.Errorf("validation pending for model %s, try again shortly", m.GetName())
	}
	return nil
}

func availableModels(items []unstructured.Unstructured, name string) ([]unstructured.Unstructured, error) {
	if name != "" {
		for i := range items {
			if items[i].GetName() == name {
				return items, modelValidation(&items[i])
			}
		}
		// Preserve the full list for the unknown-name error.
		return items, nil
	}
	var first error
	available := slices.DeleteFunc(items, func(m unstructured.Unstructured) bool {
		err := modelValidation(&m)
		if first == nil {
			first = err
		}
		return err != nil
	})
	if len(available) == 0 {
		return nil, first
	}
	return available, nil
}

// Only exclude a pair when both resources declare their formats.
func accepts(h, m *unstructured.Unstructured) bool {
	format := strings.TrimSpace(m.GetAnnotations()[modelFormat])
	if format == "" {
		return true
	}
	declared := false
	for f := range strings.SplitSeq(h.GetAnnotations()[harnessFormats], ",") {
		f = strings.TrimSpace(f)
		if f == format {
			return true
		}
		if f != "" {
			declared = true
		}
	}
	return !declared
}

func checkPair(h, m *unstructured.Unstructured) error {
	if accepts(h, m) {
		return nil
	}
	return fmt.Errorf("harness %s does not support model %s (API format %q). Choose another --harness or --model", h.GetName(), m.GetName(), m.GetAnnotations()[modelFormat])
}

func matchingModels(items, hs []unstructured.Unstructured) ([]unstructured.Unstructured, error) {
	if len(items) == 0 {
		return items, nil
	}
	items = slices.DeleteFunc(items, func(m unstructured.Unstructured) bool {
		return !slices.ContainsFunc(hs, func(h unstructured.Unstructured) bool { return accepts(&h, &m) })
	})
	if len(items) == 0 {
		if len(hs) == 1 {
			return nil, fmt.Errorf("no project model matches harness %s. Choose another --harness", hs[0].GetName())
		}
		return nil, fmt.Errorf("no project model matches the available harnesses. Add a compatible harness or model")
	}
	return items, nil
}

func chooseRuntime(ctx context.Context, c client.Client, ns, harnessName, modelName string, w *wizard.Wizard) (*unstructured.Unstructured, string, error) {
	var pick choice.Pick
	if w != nil {
		pick = w.Pick
	}
	where := "project " + ns
	hs, err := list(ctx, c, ns, harnesses)
	if err != nil {
		return nil, "", err
	}
	// A BYO runtime can skip the model entirely, even in a project with no models.
	var h *unstructured.Unstructured
	hasBYO := slices.ContainsFunc(hs, func(item unstructured.Unstructured) bool { return runtime(&item) == runtimeBYO })
	if harnessName != "" || len(hs) == 0 || (modelName == "" && hasBYO) {
		ask := pick
		if len(hs) == 1 {
			ask = nil
		}
		h, err = choice.Choose(hs, harnesses.Kind, where, harnessName, ask)
		if err != nil {
			return nil, "", err
		}
		if runtime(h) == runtimeBYO && modelName == "" {
			if w == nil {
				return h, "", nil
			}
			use, err := w.Confirm("Choose a project model for this harness?", false)
			if err != nil || !use {
				return h, "", err
			}
		}
		hs = []unstructured.Unstructured{*h}
	}
	ms, err := listModels(ctx, c, ns, modelName)
	if err != nil {
		return nil, "", err
	}
	if modelName == "" {
		ms, err = matchingModels(ms, hs)
		if err != nil {
			return nil, "", err
		}
	}
	m, err := chooseModel(ms, where, modelName, pick)
	if err != nil {
		return nil, "", err
	}
	if h != nil {
		return h, m.GetName(), checkPair(h, m)
	}
	hs = slices.DeleteFunc(hs, func(item unstructured.Unstructured) bool { return !accepts(&item, m) })
	if len(hs) == 0 {
		return nil, "", fmt.Errorf("no harness in %s supports model %s (API format %q). Choose another --model", where, m.GetName(), m.GetAnnotations()[modelFormat])
	}
	if len(hs) == 1 {
		pick = nil
	}
	h, err = choice.Choose(hs, harnesses.Kind, where, "", pick)
	return h, m.GetName(), err
}
