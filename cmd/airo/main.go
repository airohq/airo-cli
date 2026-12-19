// Command airo is the CLI of the Airo platform. Each command reads and writes
// Kubernetes resources as the kubeconfig's identity, like kubectl, and holds
// no state of its own. DESIGN.md has the grammar.
package main

import (
	"fmt"
	"os"
	"runtime/debug"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"k8s.io/cli-runtime/pkg/genericclioptions"

	"github.com/airohq/airo-cli/internal/agent"
	"github.com/airohq/airo-cli/internal/connection"
	"github.com/airohq/airo-cli/internal/credentials"
	"github.com/airohq/airo-cli/internal/generic"
	"github.com/airohq/airo-cli/internal/login"
	"github.com/airohq/airo-cli/internal/mcp"
	"github.com/airohq/airo-cli/internal/session"
	"github.com/airohq/airo-cli/internal/trigger"
	"github.com/airohq/airo-cli/internal/tunnel"
	"github.com/airohq/airo-cli/internal/ui"
)

// version is set at build time for a release (.goreleaser.yaml).
var version string

func main() {
	// Here and not in build, so that a test's switch touches no agent.
	mcp.Follow(os.Stderr)
	if err := newRootFor(os.Args[1:]).Execute(); err != nil {
		ui.PrintError(os.Stderr, err)
		os.Exit(1)
	}
}

// newRoot returns the airo command with every command below it.
func newRoot() *cobra.Command {
	root, _ := build()
	return root
}

// build returns the airo command and the kubeconfig flags its commands use.
func build() (*cobra.Command, *genericclioptions.ConfigFlags) {
	// Scope is resolved before constructing the resource client.
	flags := genericclioptions.NewConfigFlags(false)
	root := &cobra.Command{
		Use:   "airo [resource] [verb] [options]",
		Short: "Work with the Airo platform from your machine",
		Long: `Work with the Airo platform from your machine.

Use a resource's singular or plural name, or the short name the cluster
gives it: airo api-resources lists them. Every resource kind in the cluster
supports list, get, describe, edit and delete.`,
		Example: `  airo login                     # See 'airo login -h' for first-time setup
  airo project list              # List projects in your tenant
  airo agent list                # List agents in the current project
  airo agent get my-agent        # Inspect an agent from the list
  airo chat                      # Chat with the default agent`,
		Version:      buildVersion(),
		SilenceUsage: true,
		// main prints the error, styled as DESIGN.md#errors says.
		SilenceErrors: true,
	}
	var selection login.Selection
	// kubectl's --namespace and --user keep working under airo's names.
	root.SetGlobalNormalizationFunc(func(_ *pflag.FlagSet, name string) pflag.NormalizedName {
		switch name {
		case "namespace":
			name = "project"
		case "user":
			name = "account"
		case "all-namespaces":
			name = generic.AllProjectsFlag
		}
		return pflag.NormalizedName(name)
	})
	flags.AddFlags(root.PersistentFlags())
	root.PersistentFlags().Lookup("project").Usage = "project for this command"
	root.PersistentFlags().Lookup("account").Usage = "account for this command, as airo account lists them"
	root.PersistentFlags().StringVar(&selection.Tenant, "tenant", "", "tenant for this command")
	// kubectl's names for what airo calls the tenant and the platform.
	_ = root.PersistentFlags().MarkHidden("context")
	_ = root.PersistentFlags().MarkHidden("cluster")
	root.PersistentPreRunE = func(cmd *cobra.Command, args []string) error {
		return selection.Resolve(cmd, args, flags)
	}
	generic.AddResourceHandler(root, flags)
	root.SetUsageTemplate(usageTemplate)
	addGroup := func(id, title string, commands ...*cobra.Command) {
		ui.AddCommandGroup(root, id, title, commands...)
	}
	addGroup("resource", "Resource Commands",
		agent.NewCommand(flags),
		agent.NewProviderCommand(flags, func() string { return selection.Tenant }),
		connection.NewCommand(flags, func() string { return selection.Tenant }),
		credentials.NewCommand(flags, func() string { return selection.Tenant }),
		mcp.NewCommand(flags, func() string { return selection.Tenant }),
		trigger.NewCommand(flags, func() string { return selection.Tenant }),
		tunnel.NewCommand(flags),
	)
	chat := agent.NewChatCommand(flags)
	// Sessions are internal/session's, which builds on internal/agent. Chat
	// talks to one agent, so --resume completes the sessions with that one.
	if err := chat.RegisterFlagCompletionFunc("resume", session.CompleteSessions(flags, true)); err != nil {
		panic(err)
	}
	// A session is a conversation in the agents' API, not a resource, so it
	// is listed with chat (DESIGN.md#grammar).
	addGroup("chat", "Chat Commands", chat, session.NewCommand(flags))
	addGroup("auth", "Authentication Commands",
		login.NewCommand(flags, &selection),
		login.NewLogoutCommand(flags),
		login.NewWhoamiCommand(flags),
	)
	addGroup("config", "Configuration Commands",
		login.NewAccountCommand(flags),
		login.NewTenantCommand(flags, &selection),
		login.NewContextCommand(flags),
		login.NewProjectCommand(flags, &selection),
		login.NewStatusCommand(flags, &selection),
	)
	addGroup("advanced", "Advanced Commands", generic.NewApplyCommand(flags, selection.CheckProject), generic.NewCreateCommand(flags, selection.CheckProject))
	root.SetCompletionCommandGroupID("advanced")
	addGroup("other", "Other Commands",
		generic.NewAPIResourcesCommand(flags),
		generic.NewExplainCommand(flags),
		newOptionsCommand(),
		&cobra.Command{
			Use:   "version",
			Short: "Print airo's version",
			Args:  cobra.NoArgs,
			Run: func(cmd *cobra.Command, _ []string) {
				fmt.Fprintln(cmd.OutOrStdout(), "airo version "+buildVersion())
			},
		},
	)
	root.SetHelpCommandGroupID("other")
	root.AddCommand(login.NewCredentialCommand())
	login.SetUpCompletion(root, flags, &selection)
	completeNoFiles(root)
	return root, flags
}

// buildVersion is the release's version, or what go install recorded: the
// module version, such as the pseudo-version of a commit on main.
func buildVersion() string {
	if version != "" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		return info.Main.Version
	}
	return "dev"
}
