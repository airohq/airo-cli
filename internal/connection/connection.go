// Package connection implements airo connection: a tenant's Connections to
// accounts in external systems, such as a Slack workspace.
package connection

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/cli-runtime/pkg/genericclioptions"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/airohq/airo-cli/internal/dryrun"
	"github.com/airohq/airo-cli/internal/generic"
	"github.com/airohq/airo-cli/internal/ui"
	"github.com/airohq/airo-cli/internal/wizard"
)

// The kind behind airo connection, named only here. The CLI reads it as
// unstructured and uses only the fields it needs, so it depends on the
// cluster's API and on no component's Go types (connection-operator API
// v1alpha1). Another group serves a kind named Connection too, so the
// generic verbs name the resource with its group.
var connectionGVK = schema.GroupVersionKind{Group: "airohq.dev", Version: "v1alpha1", Kind: "Connection"}

const resource = "connections.airohq.dev"

// tenantLabel names a Connection's tenant. A Connection is cluster-scoped,
// and the platform admits one only with this label and a name that starts
// with the tenant's name and a hyphen.
const tenantLabel = "airohq.dev/tenant"

// Reasons of the Ready condition (connection-operator API v1alpha1).
const (
	reasonUnknownConnector = "UnknownConnector"
	reasonDuplicate        = "Duplicate"
	reasonTeamMismatch     = "TeamMismatch"
	reasonScopesMissing    = "ScopesMissing"
)

// knownConnectors are the connectors the platform documents. Connectors are
// entries in connection-operator's configuration, which no client can read,
// so the wizard offers these and takes any other name too. A name that no
// connector has fails with the operator's list of the ones that exist.
// A cluster-scoped Connector kind is planned; the wizard then offers the
// cluster's Connectors instead.
var knownConnectors = []wizard.Option{
	{Name: "slack", Note: "a Slack workspace, through Airo's Slack app"},
	{Name: "cloudevents", Note: "any system that sends CloudEvents over HTTP"},
}

const connectorSlack = "slack"

// The Tenant capabilities the connection commands need
// (DESIGN.md#capabilities-and-solutions).
var needsConnections = ui.Requirements{Capabilities: []string{"connections"}}

// How long create waits for the operator to read a new Connection, and how
// often it looks.
var (
	statusTimeout = 30 * time.Second
	pollInterval  = time.Second
)

// openBrowser is a variable so that a test opens nothing.
var openBrowser = ui.OpenBrowser

// NewCommand returns the connection resource commands. tenant returns the
// selected tenant, which owns every Connection the command creates.
func NewCommand(flags *genericclioptions.ConfigFlags, tenant func() string) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "connection",
		Aliases: []string{"connections"},
		Short:   "Manage the tenant's connections to external accounts, such as Slack",
		Long:    "Create, list, inspect, edit or delete the tenant's Connections. A Connection is one account in an external system, such as a Slack workspace, that every project of the tenant can use, as Triggers do.",
		Example: `  airo connection create
  airo connection create --connector slack
  airo connection list
  airo connection get acme-slack`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	create := newCreateCommand(flags, tenant)
	ui.Require(needsConnections, cmd, create)
	generic.Own(cmd, connectionGVK.GroupKind())
	generic.AddBasic(cmd, generic.Commands(flags, resource)...)
	ui.AddCommandGroup(cmd, "connection", "Connection Commands", create)
	return cmd
}

// options are the flags of connection create.
type options struct {
	connector      string
	slackWorkspace string
}

func newCreateCommand(flags *genericclioptions.ConfigFlags, tenant func() string) *cobra.Command {
	var o options
	var dry *dryrun.Options
	cmd := &cobra.Command{
		Use:   "create [NAME]",
		Short: "Connect an external account, such as a Slack workspace",
		Long: `Create makes a Connection for the tenant and shows its install link.

On a terminal, airo asks for what the flags leave out: the connector and
the name. It then offers to open the install link in your browser and waits
until the account is connected. Ctrl-C stops the wait; the Connection stays,
and its install link works later too.

A Connection's name starts with the tenant's name, and NAME defaults to
<tenant>-<connector>, such as acme-slack.
In scripts, give --connector; the command prints the install link and ends.`,
		Example: `  airo connection create
  airo connection create --connector slack
  airo connection create acme-support --connector slack --slack-workspace T012AB3C4`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			t := tenant()
			if t == "" {
				return errors.New("no tenant selected: choose one with --tenant NAME or airo tenant NAME")
			}
			w := wizard.WithHeader(cmd, "Creating connection in tenant "+ui.Text(t))
			if w == nil && o.connector == "" {
				return fmt.Errorf("provide --connector, such as %s", connectorNames())
			}
			name := ""
			if len(args) == 1 {
				name = args[0]
				if err := checkName(t, name); err != nil {
					return err
				}
			}
			cfg, err := flags.ToRESTConfig()
			if err != nil {
				return err
			}
			c, err := client.New(cfg, client.Options{})
			if err != nil {
				return err
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			return create(ctx, cmd.OutOrStdout(), dry.Client(c), w, t, name, o)
		},
	}
	cmd.Flags().StringVar(&o.connector, "connector", "", "the integration to connect with, such as "+connectorNames())
	cmd.Flags().StringVar(&o.slackWorkspace, "slack-workspace", "", "the ID of the only Slack workspace the install may choose, such as T012AB3C4")
	generic.CompleteFlag(cmd, "connector", func(prefix string) []string {
		names := make([]string, len(knownConnectors))
		for i, k := range knownConnectors {
			names[i] = k.Name
		}
		return generic.WithPrefix(names, prefix)
	})
	dry = dryrun.AddFlags(cmd)
	return cmd
}

func connectorNames() string {
	names := make([]string, len(knownConnectors))
	for i, k := range knownConnectors {
		names[i] = k.Name
	}
	return strings.Join(names, " or ")
}

// checkName refuses a name the platform would refuse, before anything is
// asked or sent.
func checkName(tenant, name string) error {
	if strings.TrimSpace(name) == "" {
		return errors.New("NAME cannot be empty")
	}
	if !strings.HasPrefix(name, tenant+"-") {
		return fmt.Errorf("a connection's name starts with its tenant's name and a hyphen: try %s-%s", tenant, name)
	}
	return nil
}

// create asks for what the flags leave out, creates the Connection, and
// shows how to finish connecting the account.
func create(ctx context.Context, out io.Writer, c client.Client, w *wizard.Wizard, tenant, name string, o options) error {
	var err error
	if o.connector == "" {
		if o.connector, err = w.PickOption("connector", knownConnectors, "other (enter a connector's name)"); err != nil {
			return err
		}
	}
	if o.slackWorkspace != "" && o.connector != connectorSlack {
		return fmt.Errorf("--slack-workspace is for the slack connector, not %s", o.connector)
	}
	if name == "" {
		name = tenant + "-" + o.connector
		if w != nil {
			for {
				if name, err = w.Suggested("Name", name); err != nil {
					return err
				}
				if err = checkName(tenant, name); err == nil {
					break
				}
				w.Problem(err)
				// Offer the name with the prefix it lacked.
				if strings.TrimSpace(name) != "" {
					name = tenant + "-" + name
				}
			}
		}
	}

	conn := build(tenant, name, o)
	if err := c.Create(ctx, conn); err != nil {
		if apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("connection %s exists: pick another name, or delete it with airo connection delete %s", name, name)
		}
		return needsConnections.ExplainTenant(tenant, "connections", fmt.Errorf("create connection %s: %w", name, err))
	}
	if done, err := dryrun.Finish(c); done {
		return err
	}
	fmt.Fprintf(out, "Created connection %s in tenant %s\n", name, tenant)
	fmt.Fprintf(out, "  connector: %s\n", o.connector)

	s, err := waitStatus(ctx, c, conn)
	if err != nil {
		return err
	}
	if s.reason == reasonUnknownConnector {
		// The connector can't change, so the Connection is of no use.
		if err := c.Delete(context.WithoutCancel(ctx), conn); err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("connection %s cannot connect: %s. Delete it with airo connection delete %s", name, s.message, name)
		}
		return fmt.Errorf("connection %s cannot connect, and airo deleted it: %s", name, s.message)
	}
	printStatus(out, s)
	switch {
	case s.ready:
		return nil
	case s.installURL == "":
		// Such as a cloudevents Connection whose token a platform admin
		// writes.
		if s.message != "" {
			fmt.Fprintf(out, "  waiting:   %s\n", s.message)
		}
		return nil
	case w == nil:
		return nil
	}
	open, err := w.Confirm("Open the install link in your browser?", true)
	if wizard.Canceled(err) {
		open, err = false, nil
	}
	if err != nil {
		return err
	}
	if !open {
		w.Note("Open the install link to finish. Check the connection with airo connection get " + name)
		return nil
	}
	openBrowser(s.installURL)
	w.Note("Waiting for the install to finish. Ctrl-C stops waiting; the connection stays and the link keeps working.")
	if s, err = waitInstalled(ctx, c, conn); err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	fmt.Fprintln(out, "  ready")
	if s.account != "" {
		fmt.Fprintf(out, "  account:   %s\n", s.account)
	}
	return nil
}

// build returns a new Connection with only the fields the flags set, so the
// API's defaults decide the rest.
func build(tenant, name string, o options) *unstructured.Unstructured {
	conn := &unstructured.Unstructured{}
	conn.SetGroupVersionKind(connectionGVK)
	conn.SetName(name)
	conn.SetLabels(map[string]string{tenantLabel: tenant})
	spec := map[string]any{"connector": o.connector}
	if o.slackWorkspace != "" {
		spec["slack"] = map[string]any{"teamID": o.slackWorkspace}
	}
	conn.Object["spec"] = spec
	return conn
}

// status is what a Connection's status says.
type status struct {
	// seen: the operator has read the Connection as it is now.
	seen            bool
	ready           bool
	reason, message string
	installURL      string
	webhookURL      string
	account         string
}

func statusOf(conn *unstructured.Unstructured) status {
	var s status
	s.installURL, _, _ = unstructured.NestedString(conn.Object, "status", "install", "url")
	s.webhookURL, _, _ = unstructured.NestedString(conn.Object, "status", "webhook", "url")
	s.account, _, _ = unstructured.NestedString(conn.Object, "status", "account", "name")
	conditions, _, _ := unstructured.NestedSlice(conn.Object, "status", "conditions")
	for _, item := range conditions {
		cond, _ := item.(map[string]any)
		if cond["type"] != "Ready" {
			continue
		}
		observed, found := cond["observedGeneration"]
		s.seen = !found || fmt.Sprint(observed) == fmt.Sprint(conn.GetGeneration())
		s.ready = cond["status"] == "True"
		s.reason, _ = cond["reason"].(string)
		s.message, _ = cond["message"].(string)
	}
	return s
}

// printStatus shows what the person needs next: the install link, or where
// events go.
func printStatus(out io.Writer, s status) {
	if s.ready {
		fmt.Fprintln(out, "  ready")
		if s.account != "" {
			fmt.Fprintf(out, "  account:   %s\n", s.account)
		}
	}
	if s.installURL != "" {
		fmt.Fprintf(out, "  install:   %s\n", s.installURL)
	}
	if s.webhookURL != "" {
		fmt.Fprintf(out, "  webhook:   %s\n", s.webhookURL)
	}
}

// waitStatus reads the Connection into conn until the operator has read it.
func waitStatus(ctx context.Context, c client.Client, conn *unstructured.Unstructured) (status, error) {
	var s status
	err := poll(ctx, statusTimeout, c, conn, func(got status) bool {
		s = got
		return got.seen
	})
	if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
		return s, fmt.Errorf("connection %s has no status after %s: the connection operator has not answered; are connections turned on in the tenant? It stays: check it with airo connection get %[1]s", conn.GetName(), statusTimeout)
	}
	return s, err
}

// waitInstalled reads the Connection into conn until it is Ready, or until
// the install ends in a state that waiting does not change.
func waitInstalled(ctx context.Context, c client.Client, conn *unstructured.Unstructured) (status, error) {
	var s status
	err := poll(ctx, 0, c, conn, func(got status) bool {
		s = got
		switch got.reason {
		case reasonDuplicate, reasonTeamMismatch, reasonScopesMissing:
			return got.seen
		}
		return got.ready
	})
	if err == nil && !s.ready {
		return s, fmt.Errorf("connection %s is not ready: %s. Open the install link again to retry", conn.GetName(), s.message)
	}
	return s, err
}

// poll reads conn until done, for at most timeout, or without a limit for
// zero.
func poll(ctx context.Context, timeout time.Duration, c client.Client, conn *unstructured.Unstructured, done func(status) bool) error {
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	return wait.PollUntilContextCancel(ctx, pollInterval, true, func(ctx context.Context) (bool, error) {
		if err := c.Get(ctx, client.ObjectKeyFromObject(conn), conn); err != nil {
			return false, err
		}
		return done(statusOf(conn)), nil
	})
}
