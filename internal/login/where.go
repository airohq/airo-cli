package login

// airo account, airo tenant and airo project work the same way: without a
// name they offer a picker, a name switches, "-" switches back, and list
// shows the choices with the current one marked. This file holds what the
// three share.

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"k8s.io/cli-runtime/pkg/printers"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"github.com/airohq/airo-cli/internal/picker"
	"github.com/airohq/airo-cli/internal/ui"
)

// writeWhere prints where the context's commands work: its account, tenant
// and project. Every switch ends with it.
func writeWhere(out io.Writer, cfg *clientcmdapi.Config, name string) {
	kctx := cfg.Contexts[name]
	tenant, _ := storedTenant(kctx)
	fmt.Fprintf(out, "Account: %s\n", kctx.AuthInfo)
	writeSelection(out, tenant, kctx.Namespace)
}

// alreadyIn is what a switch to the current choice prints.
func alreadyIn(out io.Writer, kind, name string) {
	fmt.Fprintf(out, "Already in %s %s\n", kind, name)
}

// askFor returns a picker for the command's choices, or nil when nobody
// can answer, such as in a script.
func askFor(cmd *cobra.Command, kind string) func([]string, int) (string, error) {
	if !ui.Interactive(cmd.InOrStdin(), cmd.OutOrStdout()) || !ui.IsTerminal(cmd.ErrOrStderr()) {
		return nil
	}
	return func(names []string, current int) (string, error) {
		return picker.One(cmd.Context(), cmd.InOrStdin(), cmd.ErrOrStderr(), kind, names, current)
	}
}

// choose returns target, or the one ask picks when target is empty. Without
// ask it names the choices instead. An empty result means the person
// canceled.
func choose(kind, target, current string, names []string, ask func([]string, int) (string, error)) (string, error) {
	if target != "" {
		return target, nil
	}
	if ask == nil {
		return "", fmt.Errorf("name the %s to switch to: %s", kind, namesOrNone(names))
	}
	return ask(names, slices.Index(names, current))
}

// previousOf resolves "-" to the choice the person switched away from.
func previousOf(kind, target string, store previousStore) (string, error) {
	if target != previousArg {
		return target, nil
	}
	if previous := store.get(); previous != "" {
		return previous, nil
	}
	return "", fmt.Errorf("this machine remembers no previous %s: name one, or choose with airo %s", kind, kind)
}

// newPreviousIn remembers the kind's choice the person switched away from,
// one per key, such as the tenant each account was in before. The file is
// named by the key, encoded, because the key can hold any character.
func newPreviousIn(kind, key string) (previousStore, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return previousStore{}, err
	}
	path := filepath.Join(dir, "airo", "previous-"+kind)
	if key != "" {
		path = filepath.Join(path, base64.RawURLEncoding.EncodeToString([]byte(key)))
	}
	return previousStore{path: path}, nil
}

// rememberPrevious stores what the person switched away from, for "-".
func rememberPrevious(store previousStore, kind, from, to string) error {
	if from == "" || from == to {
		return nil
	}
	if err := store.put(from); err != nil {
		return fmt.Errorf("switched to %s %s, but could not remember %s for airo %s -: %w", kind, to, from, kind, err)
	}
	return nil
}

// listChoices makes a list command print the choices with the current one
// marked. A flag of the list's own, such as -o yaml or -l, asks for the
// cluster's objects as kubectl prints them instead.
func listChoices(list *cobra.Command, choices func(*cobra.Command) error) {
	server, pre := list.RunE, list.PreRunE
	own := false
	list.PreRunE = func(cmd *cobra.Command, args []string) error {
		own = true
		cmd.LocalNonPersistentFlags().VisitAll(func(f *pflag.Flag) { own = own && !f.Changed })
		if own || pre == nil {
			return nil
		}
		return pre(cmd, args)
	}
	list.RunE = func(cmd *cobra.Command, args []string) error {
		if own {
			return choices(cmd)
		}
		return server(cmd, args)
	}
}

// choiceRow is one line of a list: the choice, and what it holds.
type choiceRow struct {
	name, holds string
}

// writeChoices prints the choices with the current one marked, under the
// headings CURRENT, the kind and what each holds.
func writeChoices(out io.Writer, kind, holds, current string, rows []choiceRow) error {
	if len(rows) == 0 {
		return errors.New("nothing to list")
	}
	w := printers.GetNewTabWriter(out)
	fmt.Fprintf(w, "CURRENT\t%s\t%s\n", kind, holds)
	for _, r := range rows {
		mark := ""
		if r.name == current {
			mark = "*"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\n", mark, r.name, r.holds)
	}
	return w.Flush()
}
