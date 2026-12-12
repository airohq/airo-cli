// Package connection implements airo connection: a tenant's Connections to
// accounts in external systems, such as a Slack workspace.
package connection

import (
	"cmp"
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
	"k8s.io/cli-runtime/pkg/genericclioptions"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/airohq/airo-cli/internal/await"
	"github.com/airohq/airo-cli/internal/choice"
	"github.com/airohq/airo-cli/internal/condition"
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
	reasonUnknownConnector  = "UnknownConnector"
	reasonConnectorNotReady = "ConnectorNotReady"
	reasonInstallRequired   = "InstallRequired"
	reasonUninstalled       = "Uninstalled"
	reasonNoTenant          = "NoTenant"
	reasonDuplicate         = "Duplicate"
	reasonTeamMismatch      = "TeamMismatch"
	reasonScopesMissing     = "ScopesMissing"
)

// The Tenant capabilities the connection commands need
// (DESIGN.md#capabilities-and-solutions).
var needsConnections = ui.Requirements{Capabilities: []string{"connections"}}

// How long create waits for the operator to read a new Connection.
var statusTimeout = 30 * time.Second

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
  airo connection install acme-slack
  airo connection list
  airo connection get acme-slack`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	create := newCreateCommand(flags, tenant)
	install := newInstallCommand(flags, tenant)
	ui.Require(needsConnections, cmd, create, install)
	generic.Own(cmd, connectionGVK.GroupKind())
	generic.AddBasic(cmd, generic.Commands(flags, resource)...)
	ui.AddCommandGroup(cmd, "connection", "Connection Commands", create, install)
	return cmd
}

// options are the flags of connection create.
type options struct {
	connector      string
	slackWorkspace string
	wait           *await.Options
}

func newCreateCommand(flags *genericclioptions.ConfigFlags, tenant func() string) *cobra.Command {
	var o options
	var dry *dryrun.Options
	cmd := &cobra.Command{
		Use:   "create [NAME]",
		Short: "Connect an external account, such as a Slack workspace",
		Long: `Create makes a Connection for the tenant and shows its install link.

The connectors are the cluster's Connectors, which whoever runs the
platform adds: list them with airo connector list.

On a terminal, airo asks for what the flags leave out: the connector and
the name. It then offers to open the install link in your browser and waits
until the account is connected. Ctrl-C stops the wait; the Connection stays,
and airo connection install NAME opens its link later. A script with --wait waits too, until
someone opens the link it prints.

A Connection's name starts with the tenant's name, and NAME defaults to
<tenant>-<connector>, such as acme-slack.
In scripts, --connector defaults to the cluster's only connector; the
command prints the install link and ends.`,
		Example: `  airo connection create
  airo connection create --connector slack
  airo connection create acme-support --connector slack --slack-workspace T012AB3C4`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			t := tenant()
			if t == "" {
				return errors.New("no tenant selected: choose one with `--tenant NAME` or `airo tenant NAME`")
			}
			w := wizard.WithHeader(cmd, "Creating connection in tenant "+ui.Text(t))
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
	cmd.Flags().StringVar(&o.connector, "connector", "", "the cluster's Connector to connect with, such as slack (default: the cluster's only one)")
	cmd.Flags().StringVar(&o.slackWorkspace, "slack-workspace", "", "for a connector of type slack, the ID of the only Slack workspace the install may choose, such as T012AB3C4")
	generic.CompleteFlag(cmd, "connector", CompleteConnectors(flags))
	dry = dryrun.AddFlags(cmd)
	o.wait = await.AddFlags(cmd)
	return cmd
}

func newInstallCommand(flags *genericclioptions.ConfigFlags, tenant func() string) *cobra.Command {
	var wait *await.Options
	cmd := &cobra.Command{
		Use:   "install NAME",
		Short: "Open a Connection's install link, to connect its account",
		Long: `Install opens the install link of a Connection that exists, and waits
until its account is connected.

Use it to finish an install you left, to connect again after the app was
removed from the account, or to try again after an install was refused.

On a terminal, airo opens the link in your browser and waits. Ctrl-C stops
the wait; the link works later too. A script gets the link printed, and
with --wait waits until someone has opened it and connected the account.

A Connection that is connected already has nothing to install: the command
says which account it has.`,
		Example: `  airo connection install acme-slack
  airo connection install acme-slack --wait --timeout 10m`,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: generic.FirstArg(Complete(flags, tenant)),
		RunE: func(cmd *cobra.Command, args []string) error {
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
			return install(ctx, cmd.OutOrStdout(), c, wizard.WithHeader(cmd, ""), args[0], wait)
		},
	}
	wait = await.AddFlags(cmd)
	return cmd
}

// install opens the install link of the Connection named name, and waits
// until its account is connected. w is nil in a script, which gets the
// link printed.
func install(ctx context.Context, out io.Writer, c client.Client, w *wizard.Wizard, name string, wait *await.Options) error {
	conn := &unstructured.Unstructured{}
	conn.SetGroupVersionKind(connectionGVK)
	if err := c.Get(ctx, client.ObjectKey{Name: name}, conn); err != nil {
		if apierrors.IsNotFound(err) {
			return fmt.Errorf("connection %s not found: list the tenant's with `airo connection list`", name)
		}
		return fmt.Errorf("read connection %s: %w", name, err)
	}
	s := statusOf(conn)
	if !s.seen {
		var err error
		if s, err = waitStatus(ctx, c, conn); err != nil {
			return err
		}
	}
	fmt.Fprintf(out, "Connection %s\n", name)
	printStatus(out, s)
	switch {
	case s.ready:
		return nil
	case s.reason == reasonConnectorNotReady:
		return fmt.Errorf("connection %s cannot be installed yet: %s", name, s.message)
	case !ui.WebPage(s.installURL):
		return fmt.Errorf("connection %s has no install link: %s. See why with `airo connection describe %[1]s`", name, cmp.Or(s.message, s.reason, "the cluster gave none"))
	}
	if w != nil {
		openBrowser(s.installURL)
	}
	if err := wait.Wait(ctx, out, c, w, installKind(w != nil, s), conn); err != nil {
		return err
	}
	if s := statusOf(conn); s.ready && s.account != "" {
		fmt.Fprintf(out, "  account:   %s\n", s.account)
	}
	return nil
}

// installKind is connectionKind for an install of a Connection that
// exists. Its last install may have been refused, and that state stays
// until the new install ends. So a refusal that was there at the start
// doesn't end the wait: only one that came after does.
func installKind(installing bool, start status) await.Kind {
	k := connectionKind(installing)
	plain := k
	changed := false
	k.State = func(_ context.Context, _ client.Client, obj *unstructured.Unstructured) await.State {
		st := plain.ReadyState(obj)
		now := statusOf(obj)
		if now.reason != start.reason || now.message != start.message {
			changed = true
		}
		if st.Refused && !changed {
			st.Refused, st.Why = false, "waiting for the install"
		}
		return st
	}
	return k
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
		// A named connector is the person's: the cluster says in the
		// Connection's status whether it exists, and the Connection works
		// once it does.
		var pick choice.Pick
		if w != nil {
			pick = w.Pick
		}
		connector, err := chooseConnector(ctx, c, tenant, "", pick)
		if err != nil {
			return err
		}
		o.connector = connector.Name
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
			return fmt.Errorf("connection %s exists: pick another name, or delete it with `airo connection delete %s`", name, name)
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
	printStatus(out, s)
	if s.ready {
		return nil
	}
	installing := false
	if w != nil && ui.WebPage(s.installURL) && s.reason != reasonConnectorNotReady {
		open, err := w.Confirm("Open the install link in your browser?", true)
		if wizard.Canceled(err) {
			open, err = false, nil
		}
		if err != nil {
			return err
		}
		if open {
			openBrowser(s.installURL)
			installing = true
		}
	}
	if err := o.wait.Wait(ctx, out, c, w, connectionKind(installing), conn); err != nil {
		return err
	}
	if s := statusOf(conn); s.ready && s.account != "" {
		fmt.Fprintf(out, "  account:   %s\n", s.account)
	}
	return nil
}

// connectionKind is what --wait knows of a Connection's Ready reasons. A
// refused install takes a new one; a blocked Connection waits for a
// person to install the app, or for its Connector. installing: the person
// is installing, so the wait goes on until the install ends.
func connectionKind(installing bool) await.Kind {
	k := await.Kind{
		Noun:    "connection",
		Refused: []string{reasonDuplicate, reasonTeamMismatch, reasonScopesMissing},
		Blocked: []string{reasonUnknownConnector, reasonConnectorNotReady, reasonNoTenant},
	}
	if !installing {
		k.Blocked = append(k.Blocked, reasonInstallRequired, reasonUninstalled)
	}
	return k
}

// build returns a new Connection with only the fields the flags set, so the
// API's defaults decide the rest.
func build(tenant, name string, o options) *unstructured.Unstructured {
	conn := &unstructured.Unstructured{}
	conn.SetGroupVersionKind(connectionGVK)
	conn.SetName(name)
	conn.SetLabels(map[string]string{tenantLabel: tenant})
	spec := map[string]any{"connectorRef": map[string]any{"name": o.connector}}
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

// statusOf reads what a Connection's status says, without terminal
// controls: the operator and the external account, such as a Slack
// workspace's name, write it.
func statusOf(conn *unstructured.Unstructured) status {
	var s status
	s.installURL = textAt(conn, "status", "install", "url")
	s.webhookURL = textAt(conn, "status", "webhook", "url")
	s.account = textAt(conn, "status", "account", "name")
	r := condition.ReadyOf(conn)
	s.seen, s.ready, s.reason, s.message = r.Seen, r.True, r.Reason, ui.Text(r.Message)
	return s
}

// textAt returns the string field at path, without terminal controls.
func textAt(obj *unstructured.Unstructured, path ...string) string {
	s, _, _ := unstructured.NestedString(obj.Object, path...)
	return ui.Text(s)
}

// printStatus shows what the person needs next: the install link, or where
// events go.
func printStatus(out io.Writer, s status) {
	if s.ready {
		fmt.Fprintln(out, "  "+ui.NewStyles(out).Succeeded("ready"))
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

// waitStatus reads the Connection into conn until the operator has read it,
// for the install link the command prints.
func waitStatus(ctx context.Context, c client.Client, conn *unstructured.Unstructured) (status, error) {
	var s status
	err := condition.Wait(ctx, c, conn, statusTimeout, func(conn *unstructured.Unstructured) bool {
		s = statusOf(conn)
		return s.seen
	})
	if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
		return s, fmt.Errorf("connection %s has no status after %s: the connection operator has not answered; are connections turned on in the tenant? It stays: check it with `airo connection get %[1]s`", conn.GetName(), statusTimeout)
	}
	return s, err
}
