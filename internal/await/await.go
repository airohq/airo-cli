// Package await implements --wait and --timeout of the commands that create
// or change resources. It waits until each resource is ready: its Ready
// condition is True for the resource's current generation, as kubectl wait
// --for=condition=Ready reads it. A script waits only with --wait; a
// wizard waits unless --wait=false (DESIGN.md#flags).
package await

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/spf13/cobra"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/airohq/airo-cli/internal/condition"
	"github.com/airohq/airo-cli/internal/ui"
	"github.com/airohq/airo-cli/internal/wizard"
)

// DefaultTimeout is --timeout's default: long enough for an Agent's image.
const DefaultTimeout = 5 * time.Minute

// Options are the flags --wait and --timeout. A nil *Options never waits.
type Options struct {
	wait, set bool
	timeout   time.Duration
}

// AddFlags adds --wait and --timeout to cmd.
func AddFlags(cmd *cobra.Command) *Options {
	o := &Options{}
	cmd.Flags().BoolVar(&o.wait, "wait", false, "wait until the cluster has made the resources ready (default: true on a terminal's wizard, false in scripts)")
	cmd.Flags().DurationVar(&o.timeout, "timeout", DefaultTimeout, "how long --wait waits")
	cmd.PreRunE = chain(cmd.PreRunE, func(cmd *cobra.Command, _ []string) error {
		o.set = cmd.Flags().Changed("wait")
		if o.timeout <= 0 {
			return errors.New("`--timeout` must be more than 0")
		}
		return nil
	})
	return o
}

// For returns Options that wait for at most timeout, as --wait does.
func For(timeout time.Duration) *Options {
	return &Options{wait: true, set: true, timeout: timeout}
}

// Unset returns Options as a command gets them without --wait, with
// timeout: for tests.
func Unset(timeout time.Duration) *Options {
	return &Options{timeout: timeout}
}

func chain(first, then func(*cobra.Command, []string) error) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		if first != nil {
			if err := first(cmd, args); err != nil {
				return err
			}
		}
		return then(cmd, args)
	}
}

// Waits reports whether the command waits: --wait as given, else in a
// wizard only.
func (o *Options) Waits(inWizard bool) bool {
	switch {
	case o == nil:
		return false
	case o.set:
		return o.wait
	}
	return inWizard
}

// State is what a resource's status says.
type State struct {
	// Ready: the resource is ready for its current generation.
	Ready bool
	// Seen: its controller has answered for the current generation.
	Seen bool
	// Refused: waiting does not change it, such as a Trigger whose filter
	// does not compile.
	Refused bool
	// Blocked: it waits for a person or another resource, such as an
	// install. A wizard stops waiting; a script with --wait waits on.
	Blocked bool
	// Why says what it waits for, or why it was refused.
	Why string
}

// Kind is what a command knows of its kind's Ready reasons.
type Kind struct {
	// Noun is the kind's word in airo, such as trigger.
	Noun string
	// Resume is the command to continue an interrupted setup.
	Resume string
	// Refused and Blocked are Ready reasons, as State says.
	Refused, Blocked []string
	// State, when set, reads a resource's state in place of its Ready
	// condition, as an Agent's needs.
	State func(ctx context.Context, c client.Client, obj *unstructured.Unstructured) State
}

func (k Kind) stateOf(ctx context.Context, c client.Client, obj *unstructured.Unstructured) State {
	if k.State != nil {
		return k.State(ctx, c, obj)
	}
	return k.ReadyState(obj)
}

// ReadyState reads a resource's state from its Ready condition, for a
// State that changes only part of it.
func (k Kind) ReadyState(obj *unstructured.Unstructured) State {
	r := condition.ReadyOf(obj)
	s := State{Seen: r.Seen && r.Reason != "", Why: r.Message}
	if s.Why == "" {
		s.Why = r.Reason
	}
	if s.Seen {
		s.Ready = r.True
		s.Refused = !r.True && slices.Contains(k.Refused, r.Reason)
		s.Blocked = !r.True && slices.Contains(k.Blocked, r.Reason)
	}
	if !s.Seen {
		s.Why = "waiting for the cluster to answer"
	}
	return s
}

// Wait waits until each of objs is ready, if the command waits. w is the
// command's wizard, or nil in a script. A wizard shows the wait as a
// spinner, and ends it early without an error at a blocked state, at the
// timeout or at Ctrl-C, with "  ! not ready: WHY" on out. A script's wait
// fails instead. Either prints "  ✓ ready" when every resource is, and fails
// for a refused one. The resources stay whatever happens: the cluster's
// state is behind, not the resource.
func (o *Options) Wait(ctx context.Context, out io.Writer, c client.Client, w *wizard.Wizard, k Kind, objs ...*unstructured.Unstructured) error {
	if !o.Waits(w != nil) || len(objs) == 0 {
		return nil
	}
	waiting, cancel := context.WithTimeout(ctx, o.timeout)
	defer cancel()
	var last State
	at := objs[0]
	poll := func(ctx context.Context, report func(string)) error {
		for _, obj := range objs {
			at = obj
			err := condition.Wait(ctx, c, obj, 0, func(u *unstructured.Unstructured) bool {
				last = k.stateOf(ctx, c, u)
				// The cluster writes it, and the terminal shows it.
				last.Why = ui.Text(last.Why)
				report(last.Why)
				return last.Ready || last.Refused || (w != nil && last.Blocked)
			})
			if err != nil || !last.Ready {
				return err
			}
		}
		return nil
	}
	subject := k.Noun + " " + nameOf(objs[0])
	if len(objs) > 1 {
		subject = fmt.Sprintf("%d %ss", len(objs), k.Noun)
	}
	var err error
	if w != nil {
		err = w.SpinUntilReady(waiting, subject, poll)
	} else {
		err = poll(waiting, func(string) {})
	}
	name := k.Noun + " " + nameOf(at)
	describe := fmt.Sprintf("airo %s describe %s", k.Noun, at.GetName())
	stays := "It stays: see why with " + ui.Code(describe)
	styles := ui.NewStyles(out)
	notReady := func() error {
		fmt.Fprintln(out, "  "+styles.NeedsAttention("not ready: "+last.Why))
		if k.Resume != "" {
			w.Next("Continue setup with:", k.Resume)
		} else {
			w.Next("It works once it is ready. See why with:", describe)
		}
		return nil
	}
	timedOut := waiting.Err() != nil && ctx.Err() == nil
	switch {
	case err == nil && last.Ready:
		fmt.Fprintln(out, "  "+styles.Succeeded("ready"))
		return nil
	case err == nil && last.Refused:
		return fmt.Errorf("%s cannot become ready: %s. %s", name, last.Why, stays)
	case err == nil && last.Blocked:
		return notReady()
	case timedOut && w != nil:
		return notReady()
	case timedOut && !last.Seen:
		return fmt.Errorf("%s has no status after %s: the cluster has not answered; are %ss turned on? %s", name, o.timeout, k.Noun, stays)
	case timedOut:
		return fmt.Errorf("%s is not ready after %s: %s. %s", name, o.timeout, last.Why, stays)
	case w != nil && errors.Is(err, context.Canceled):
		// Ctrl-C ends the wait, not the work.
		return notReady()
	}
	return err
}

func nameOf(obj *unstructured.Unstructured) string {
	if obj.GetNamespace() == "" {
		return obj.GetName()
	}
	return obj.GetNamespace() + "/" + obj.GetName()
}
