package credentials

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"time"

	"github.com/spf13/cobra"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	m "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/cli-runtime/pkg/genericclioptions"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/airohq/airo-cli/internal/await"
	"github.com/airohq/airo-cli/internal/condition"
	"github.com/airohq/airo-cli/internal/generic"
	"github.com/airohq/airo-cli/internal/ui"
	"github.com/airohq/airo-cli/internal/wizard"
)

var ProviderKind = schema.GroupVersionKind{Group: "models.airohq.dev", Version: "v1alpha1", Kind: "Provider"}
var providers = ProviderKind.GroupVersion().WithResource("providers")

func ProviderSetup(flags *genericclioptions.ConfigFlags, tenant func() string) *cobra.Command {
	var stdin bool
	var waiting *await.Options
	cmd := &cobra.Command{Use: "setup NAME", Short: "Supply or rotate the API key for a provider", Args: cobra.ExactArgs(1),
		ValidArgsFunction: generic.FirstArg(generic.Names(flags, providers.Resource+"."+providers.Group, func() string { return generic.TenantLabel + "=" + tenant() })),
		RunE: func(c *cobra.Command, args []string) error {
			cfg, err := flags.ToRESTConfig()
			if err != nil {
				return err
			}
			d, err := client.New(cfg, client.Options{})
			if err != nil {
				return err
			}
			p, err := get(c.Context(), d, ProviderKind, args[0])
			if err != nil {
				return err
			}
			return Setup(c, d, p, tenant(), false, stdin, waiting)
		}}
	waiting = await.AddFlags(cmd)
	stdinFlag(cmd, &stdin)
	return cmd
}

func field(o *unstructured.Unstructured, path ...string) string {
	value, _, _ := unstructured.NestedString(o.Object, path...)
	return value
}

func resume(out io.Writer, name string) {
	ui.Next(out, "Continue setup with:", "airo provider setup "+name)
}

func Setup(c *cobra.Command, d client.Client, p *unstructured.Unstructured, tenant string, created, stdin bool, waiting *await.Options) error {
	if tenant == "" || p.GetLabels()[generic.TenantLabel] != tenant {
		return errors.New("select the provider's tenant first")
	}
	ctx, stop := signal.NotifyContext(c.Context(), os.Interrupt)
	defer stop()
	c.SetContext(ctx)
	out := c.ErrOrStderr()
	name := p.GetName()
	w := wizard.WithHeader(c, "")
	if !created {
		fmt.Fprintf(out, "Provider %s in tenant %s\n", name, ui.Text(tenant))
	}
	r, err := providerRequest(ctx, d, p)
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		fmt.Fprintln(out, "Provider setup is pending.")
		resume(out, name)
		if stdin || waiting.Waits(false) {
			return err
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("%w. Resume with %s", err, ui.Code("airo provider setup "+name))
	}
	if !created && condition.ReadyOf(p).True && !stdin {
		fmt.Fprintln(out, "This provider is ready. Continuing will replace its API key.")
	}
	showDestination(out, r)
	link := field(r, "status", "setup", "url")
	if !ui.WebPage(link) {
		link = ""
	}
	if !stdin && w == nil && link != "" {
		fmt.Fprintln(out, "Add the API key in your browser:")
		fmt.Fprintln(out, ui.Link(out, link, link))
	}
	if !stdin && w == nil {
		if !created {
			return errors.New("use a terminal or pass `--from-stdin`")
		}
		resume(out, name)
		return waitForModels(ctx, out, d, p, nil, waiting)
	}
	pending := !stdin && condition.ReadyOf(r).True && condition.ReadyOf(p).Reason == "CredentialsRequired"
	browser := false
	if !stdin && !pending {
		choices := []string{"Enter the API key here"}
		if link != "" {
			choices = append(choices, "Open the setup page")
		}
		choices = append(choices, "Finish later")
		choice, err := w.Pick("setup method", choices)
		if wizard.Canceled(err) || ctx.Err() != nil || choice == "Finish later" {
			resume(out, name)
			return nil
		}
		if err != nil {
			return err
		}
		browser = choice == "Open the setup page"
	}
	if browser {
		fmt.Fprintln(out, "Enter the API key on the setup page:")
		fmt.Fprintln(out, ui.Link(out, link, link))
		ui.OpenBrowser(link)
	} else if !pending {
		if err := submit(c, d, r, stdin); err != nil {
			if !stdin && (wizard.Canceled(err) || ctx.Err() != nil) {
				resume(out, name)
				return nil
			}
			return fmt.Errorf("%w. Retry with %s", err, ui.Code("airo provider setup "+name))
		}
		fmt.Fprintln(out, ui.NewStyles(out).Succeeded("API key stored"))
	}
	return waitForModels(ctx, out, d, p, w, waiting)
}

func get(ctx context.Context, d client.Client, kind schema.GroupVersionKind, name string) (*unstructured.Unstructured, error) {
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(kind)
	err := d.Get(ctx, client.ObjectKey{Name: name}, obj)
	return obj, err
}

// Wait for both controllers before displaying a link or accepting a key.
func providerRequest(ctx context.Context, d client.Client, p *unstructured.Unstructured) (*unstructured.Unstructured, error) {
	var r *unstructured.Unstructured
	err := wait.PollUntilContextTimeout(ctx, time.Second, 15*time.Second, true, func(ctx context.Context) (bool, error) {
		latest, err := get(ctx, d, ProviderKind, p.GetName())
		if err != nil {
			return false, err
		}
		if latest.GetUID() != p.GetUID() || latest.GetGeneration() != p.GetGeneration() {
			return false, errors.New("provider changed during setup")
		}
		*p = *latest
		ready := condition.ReadyOf(p)
		if !ready.Seen {
			return false, nil
		}
		if ready.Reason == "InvalidEndpoint" {
			return false, errors.New("check the provider endpoint")
		}
		request := field(p, "status", "request")
		audience := field(p, "status", "audience")
		if request == "" || audience == "" {
			return false, nil
		}
		r, err = get(ctx, d, requests.GroupVersion().WithKind("CredentialRequest"), request)
		if apierrors.IsNotFound(err) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if r.GetLabels()[generic.TenantLabel] != p.GetLabels()[generic.TenantLabel] {
			return false, errors.New("credential request belongs to a different tenant")
		}
		if field(r, "spec", "audience") != audience {
			if field(p, "spec", "credentialRef", "name") != "" {
				return false, fmt.Errorf("copy the provider's status.audience to spec.audience on credential request %s", request)
			}
			return false, nil
		}
		if field(p, "spec", "credentialRef", "name") == "" && !m.IsControlledBy(r, p) {
			return false, errors.New("the provider does not own its credential request")
		}
		return condition.ReadyOf(r).Seen, nil
	})
	return r, err
}

func waitForModels(ctx context.Context, out io.Writer, d client.Client, p *unstructured.Unstructured, w *wizard.Wizard, waiting *await.Options) error {
	if !waiting.Waits(w != nil) {
		return nil
	}
	original := p.DeepCopy()
	old := field(original, "status", "secretVersion")
	k := await.Kind{Noun: "provider", Resume: "airo provider setup " + p.GetName(), Refused: []string{"DiscoveryFailed", "InvalidModels", "InvalidEndpoint", "ResourceConflict"}}
	complete := false
	k.State = func(_ context.Context, _ client.Client, obj *unstructured.Unstructured) await.State {
		if obj.GetUID() != original.GetUID() || obj.GetGeneration() != original.GetGeneration() {
			return await.State{Refused: true, Seen: true, Why: "provider changed during setup"}
		}
		state := k.ReadyState(obj)
		sameKey := state.Ready && field(obj, "status", "secretVersion") == old
		previousFailure := condition.ReadyOf(obj).Reason == "DiscoveryFailed" && condition.ReadyOf(original).Reason == "DiscoveryFailed"
		if sameKey || previousFailure {
			return await.State{Seen: true, Why: "waiting for the new key"}
		}
		if condition.ReadyOf(obj).Reason == "CredentialsRequired" {
			state.Why = "waiting for the key and model discovery"
		}
		complete = state.Ready
		return state
	}
	if err := waiting.Wait(ctx, out, d, w, k, p); err != nil {
		return err
	}
	if complete {
		ui.Next(out, "List the models in this project with:", "airo modelconfig list")
	}
	return nil
}
