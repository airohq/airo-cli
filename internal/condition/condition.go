// Package condition reads a resource's Ready condition, as the platform's
// operators write it, and waits for it to change.
package condition

import (
	"context"
	"fmt"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/wait"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Interval is how often Wait reads the resource. A test shortens it.
var Interval = time.Second

// Ready is what a resource's Ready condition says.
type Ready struct {
	// Seen: the resource's controller has read the resource as it is now.
	Seen bool
	// True: the condition's status is True.
	True            bool
	Reason, Message string
}

// ReadyOf returns the Ready condition of obj. A condition without an
// observedGeneration counts as current.
func ReadyOf(obj *unstructured.Unstructured) Ready {
	var r Ready
	conditions, _, _ := unstructured.NestedSlice(obj.Object, "status", "conditions")
	for _, item := range conditions {
		cond, _ := item.(map[string]any)
		if cond["type"] != "Ready" {
			continue
		}
		observed, found := cond["observedGeneration"]
		r.Seen = !found || fmt.Sprint(observed) == fmt.Sprint(obj.GetGeneration())
		r.True = cond["status"] == "True"
		r.Reason, _ = cond["reason"].(string)
		r.Message, _ = cond["message"].(string)
	}
	return r
}

// Wait reads obj until done returns true, for at most timeout, or without a
// limit for zero. A timeout returns context.DeadlineExceeded.
func Wait(ctx context.Context, c client.Client, obj *unstructured.Unstructured, timeout time.Duration, done func(*unstructured.Unstructured) bool) error {
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	return wait.PollUntilContextCancel(ctx, Interval, true, func(ctx context.Context) (bool, error) {
		if err := c.Get(ctx, client.ObjectKeyFromObject(obj), obj); err != nil {
			return false, err
		}
		return done(obj), nil
	})
}
