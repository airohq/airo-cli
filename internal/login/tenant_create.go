package login

import (
	"context"
	"fmt"
	"time"

	"github.com/spf13/cobra"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/cli-runtime/pkg/genericclioptions"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/airohq/airo-cli/internal/await"
	"github.com/airohq/airo-cli/internal/condition"
	"github.com/airohq/airo-cli/internal/dryrun"
)

func newTenantCreate(flags *genericclioptions.ConfigFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:    "create NAME",
		Short:  "Create a customer tenant as a platform admin",
		Hidden: true,
		Args:   cobra.ExactArgs(1),
	}
	var caps []string
	var timeout time.Duration
	var ready bool
	cmd.Flags().StringSliceVar(&caps, "capability", nil, "capabilities to enable instead of the platform defaults")
	cmd.Flags().BoolVar(&ready, "wait", false, "wait for the default project and platform namespace")
	cmd.Flags().DurationVar(&timeout, "timeout", await.DefaultTimeout, "how long --wait waits")
	dry := dryrun.AddFlags(cmd)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if timeout <= 0 {
			return fmt.Errorf("`--timeout` must be more than 0")
		}
		name := args[0]
		tenant := &unstructured.Unstructured{}
		tenant.SetGroupVersionKind(tenantResource.GroupVersion().WithKind("Tenant"))
		tenant.SetName(name)
		if cmd.Flags().Changed("capability") {
			if len(caps) == 0 {
				return fmt.Errorf("name at least one capability")
			}
			labels := map[string]string{}
			for _, capability := range caps {
				labels["capabilities.airohq.dev/"+capability] = "true"
			}
			tenant.SetLabels(labels)
		}
		cfg, err := flags.ToRESTConfig()
		if err != nil {
			return err
		}
		c, err := client.New(cfg, client.Options{})
		if err != nil {
			return err
		}
		c = dry.Client(c)
		ctx := cmd.Context()
		if err := c.Create(ctx, tenant); err != nil {
			return fmt.Errorf("create tenant %s: %w", name, err)
		}
		if done, err := dryrun.Finish(c); done || err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Tenant %s created\n", name)
		if err := requestIdentitySync(ctx, c); err != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "Warning: could not request immediate identity sync (%v). The next scheduled sync will pick up the tenant.\n", err)
		}
		if !ready {
			return nil
		}
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		for _, ns := range []struct{ name, owner string }{{name + defaultProjectSuffix, name}, {name + "-platform", "platform"}} {
			if err := waitForTenantNamespace(ctx, c, ns.name, ns.owner); err != nil {
				return fmt.Errorf("waiting for namespace %s: %w", ns.name, err)
			}
		}
		fmt.Fprintln(cmd.OutOrStdout(), "Default project and platform namespace ready")
		return nil
	}
	return cmd
}

// Only request an earlier run. The platform discovers Tenants on its own schedule.
func requestIdentitySync(ctx context.Context, c client.Client) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	target := &unstructured.Unstructured{}
	target.SetAPIVersion("infra.contrib.fluxcd.io/v1alpha2")
	target.SetKind("Terraform")
	target.SetNamespace("identity")
	target.SetName("auth0")
	patch := fmt.Sprintf(`{"metadata":{"annotations":{"reconcile.fluxcd.io/requestedAt":%q}}}`, time.Now().UTC().Format(time.RFC3339Nano))
	return c.Patch(ctx, target, client.RawPatch(types.MergePatchType, []byte(patch)))
}

func waitForTenantNamespace(ctx context.Context, c client.Client, name, owner string) error {
	return wait.PollUntilContextCancel(ctx, condition.Interval, true, func(ctx context.Context) (bool, error) {
		ns := &unstructured.Unstructured{}
		ns.SetGroupVersionKind(projectResource.GroupVersion().WithKind("Namespace"))
		err := c.Get(ctx, client.ObjectKey{Name: name}, ns)
		if apierrors.IsNotFound(err) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if actual := ns.GetLabels()[tenantLabel]; actual != "" && actual != owner {
			return false, fmt.Errorf("belongs to tenant %s", actual)
		}
		phase, _, err := unstructured.NestedString(ns.Object, "status", "phase")
		return phase == "Active" && ns.GetLabels()[tenantLabel] == owner, err
	})
}
