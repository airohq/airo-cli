package login

import (
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"k8s.io/cli-runtime/pkg/genericclioptions"
	"k8s.io/cli-runtime/pkg/printers"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"github.com/airohq/airo-cli/internal/generic"
	"github.com/airohq/airo-cli/internal/picker"
	"github.com/airohq/airo-cli/internal/ui"
)

// NewAccountCommand returns the account command.
func NewAccountCommand(flags *genericclioptions.ConfigFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "account [NAME]",
		Aliases: []string{"accounts"},
		Short:   "Switch between the accounts you signed in as",
		Long: `Account switches who your commands run as, for every later command of airo
and kubectl. An account is one person you signed in as with airo login, such
as your company and your personal email. Switching returns to the tenant and
project you last used as that account.

Without a name it offers an inline choice. --account runs one command as
another account instead.`,
		Example: `  airo account                       # choose from a picker
  airo account anna@example.com      # switch to this account
  airo account list
  airo agent list --account anna@example.com   # one command as another account`,
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: generic.FirstArg(completeAccounts(flags)),
		RunE: func(cmd *cobra.Command, args []string) error {
			access := flags.ToRawKubeConfigLoader().ConfigAccess()
			target := ""
			if len(args) == 1 {
				target = args[0]
			}
			var ask func([]string, int) (string, error)
			if ui.Interactive(cmd.InOrStdin(), cmd.OutOrStdout()) && ui.IsTerminal(cmd.ErrOrStderr()) {
				ask = func(names []string, current int) (string, error) {
					return picker.One(cmd.Context(), cmd.InOrStdin(), cmd.ErrOrStderr(), "account", names, current)
				}
			}
			return switchAccount(cmd.OutOrStdout(), access, target, ask)
		},
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "List your accounts and their tenants",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return listAccounts(cmd.OutOrStdout(), flags.ToRawKubeConfigLoader().ConfigAccess())
		},
	})
	return cmd
}

// NewLogoutCommand returns the logout command.
func NewLogoutCommand(flags *genericclioptions.ConfigFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "logout [ACCOUNT]",
		Short: "Remove an account and its tenants from this machine",
		Long: `Logout removes an account from this machine: its tokens and its tenants.
Without a name it removes the current account. Your other accounts stay, and
if the current one was removed, another one becomes current.`,
		Example: `  airo logout
  airo logout anna@example.com`,
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: generic.FirstArg(completeAccounts(flags)),
		RunE: func(cmd *cobra.Command, args []string) error {
			account := ""
			if len(args) == 1 {
				account = args[0]
			}
			return logout(cmd.OutOrStdout(), flags.ToRawKubeConfigLoader().ConfigAccess(), account)
		},
	}
}

// switchAccount makes the account's last context current. An empty target
// is chosen with ask, which is nil when there is nobody to ask.
func switchAccount(out io.Writer, access clientcmd.ConfigAccess, target string, ask func([]string, int) (string, error)) error {
	cfg, err := access.GetStartingConfig()
	if err != nil {
		return err
	}
	names := accounts(cfg)
	if len(names) == 0 {
		return errors.New("no account: sign in with airo login")
	}
	current := currentAccount(cfg)
	if target == "" {
		if ask == nil {
			return fmt.Errorf("name the account to switch to: %s", strings.Join(names, ", "))
		}
		if target, err = ask(names, slices.Index(names, current)); err != nil || target == "" {
			return err
		}
	}
	name, err := accountContext(cfg, target)
	if err != nil {
		return err
	}
	if target == current {
		fmt.Fprintf(out, "Already in account %s\n", target)
		return nil
	}
	makeCurrent(cfg, name)
	if err := clientcmd.ModifyConfig(access, *cfg, true); err != nil {
		return err
	}
	tenant, _ := storedTenant(cfg.Contexts[name])
	fmt.Fprintf(out, "Account: %s\n", target)
	writeSelection(out, tenant, cfg.Contexts[name].Namespace)
	return nil
}

// currentAccount is the account of the current context, or none.
func currentAccount(cfg *clientcmdapi.Config) string {
	if c := cfg.Contexts[cfg.CurrentContext]; c != nil {
		if _, err := oidcFrom(cfg.AuthInfos[c.AuthInfo]); err == nil {
			return c.AuthInfo
		}
	}
	return ""
}

func listAccounts(out io.Writer, access clientcmd.ConfigAccess) error {
	cfg, err := access.GetStartingConfig()
	if err != nil {
		return err
	}
	names := accounts(cfg)
	if len(names) == 0 {
		return errors.New("no account: sign in with airo login")
	}
	current := currentAccount(cfg)
	w := printers.GetNewTabWriter(out)
	fmt.Fprintln(w, "CURRENT\tACCOUNT\tTENANTS")
	for _, name := range names {
		var tenants []string
		for _, c := range contextsOf(cfg, name) {
			if t, err := storedTenant(cfg.Contexts[c]); err == nil && t != "" {
				tenants = append(tenants, t)
			}
		}
		mark := ""
		if name == current {
			mark = "*"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\n", mark, name, namesOrNone(tenants))
	}
	return w.Flush()
}

// logout removes the account's contexts, user entry and cached tokens. The
// platform's cluster entry stays for the other accounts and the next sign-in.
func logout(out io.Writer, access clientcmd.ConfigAccess, account string) error {
	cfg, err := access.GetStartingConfig()
	if err != nil {
		return err
	}
	if account == "" {
		if account = currentAccount(cfg); account == "" {
			return errors.New("no account selected: name the account to remove")
		}
	}
	o, err := oidcFrom(cfg.AuthInfos[account])
	if err != nil || !slices.Contains(accounts(cfg), account) {
		return fmt.Errorf("no account %q: your accounts are %s", account, namesOrNone(accounts(cfg)))
	}
	// The entry's own session finds its tokens: an entry from before
	// sessions has none, and its tokens are at the path without one.
	current := currentAccount(cfg) == account
	for _, name := range contextsOf(cfg, account) {
		delete(cfg.Contexts, name)
	}
	delete(cfg.AuthInfos, account)
	next := ""
	if current {
		cfg.CurrentContext = ""
		if rest := accounts(cfg); len(rest) > 0 {
			if next, err = accountContext(cfg, rest[0]); err == nil {
				makeCurrent(cfg, next)
			}
		}
	}
	if err := clientcmd.ModifyConfig(access, *cfg, true); err != nil {
		return err
	}
	if path, err := o.cachePath(); err == nil {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("removed account %s, but not its tokens in %s: %w", account, path, err)
		}
	}
	fmt.Fprintf(out, "Removed account %s\n", account)
	if next != "" {
		fmt.Fprintf(out, "Account: %s\n", cfg.Contexts[next].AuthInfo)
	}
	return nil
}

// completeAccounts lists the accounts in the kubeconfig. It needs no network.
func completeAccounts(flags *genericclioptions.ConfigFlags) func(string) []string {
	return func(prefix string) []string {
		cfg, err := flags.ToRawKubeConfigLoader().ConfigAccess().GetStartingConfig()
		if err != nil {
			return nil
		}
		return generic.WithPrefix(accounts(cfg), prefix)
	}
}
