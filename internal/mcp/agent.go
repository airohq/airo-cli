package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/airohq/airo-cli/internal/login"
)

// localAgent is the configuration of the agent on this machine that MCPs
// are installed into. Claude Code is the one airo supports.
type localAgent interface {
	// Available reports whether the agent is installed on this machine.
	Available() bool
	// Add adds an MCP server under name, from its JSON definition.
	Add(ctx context.Context, name, definition string) error
	// Remove removes the MCP server under name. One that is not there is
	// no error.
	Remove(ctx context.Context, name string) error
}

// agentName is how messages name the local agent.
const agentName = "Claude Code"

// agentTimeout bounds one call of the agent's CLI.
const agentTimeout = 30 * time.Second

// newAgent returns the local agent. A variable so that a test changes no
// real configuration.
var newAgent = func() localAgent { return claudeCode{} }

// claudeCode changes Claude Code's user-scope MCP servers through its own
// CLI, so airo never writes Claude Code's files.
type claudeCode struct{}

func (claudeCode) Available() bool {
	_, err := exec.LookPath("claude")
	return err == nil
}

func (claudeCode) Add(ctx context.Context, name, definition string) error {
	_, err := claude(ctx, "mcp", "add-json", "--scope", "user", name, definition)
	return err
}

func (claudeCode) Remove(ctx context.Context, name string) error {
	out, err := claude(ctx, "mcp", "remove", "--scope", "user", name)
	if err != nil && strings.Contains(out, "No MCP server") {
		return nil
	}
	return err
}

// claude runs Claude Code's CLI and returns what it printed.
func claude(ctx context.Context, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, agentTimeout)
	defer cancel()
	var out bytes.Buffer
	cmd := exec.CommandContext(ctx, "claude", args...)
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		// The definition is the last argument of add-json: it holds no
		// token, but it is long, and the output says what went wrong.
		return out.String(), fmt.Errorf("claude %s: %s", strings.Join(args[:min(len(args), 2)], " "), firstLine(out.String(), err))
	}
	return out.String(), nil
}

func firstLine(text string, err error) string {
	if line, _, _ := strings.Cut(strings.TrimSpace(text), "\n"); line != "" {
		return line
	}
	return err.Error()
}

// executable is the path of this airo, which the agent runs for the
// headers. A variable so that a test names its own.
var executable = os.Executable

// definition is the MCP server as the agent stores it: an HTTP server whose
// Authorization header comes from airo each time the agent connects. The
// helper names the account by its context, so the token is that person's
// whoever is active when the agent runs it.
func definition(e installed) (string, error) {
	exe, err := executable()
	if err != nil {
		return "", err
	}
	helper := []string{exe, "mcp", "headers", "--context", e.Context, "--audience", e.Audience}
	if e.Kubeconfig != "" {
		helper = append(helper, "--kubeconfig", e.Kubeconfig)
	}
	for i, word := range helper {
		helper[i] = shellQuote(word)
	}
	data, err := json.Marshal(map[string]string{
		"type":          "http",
		"url":           e.URL,
		"headersHelper": strings.Join(helper, " "),
	})
	return string(data), err
}

// shellQuote quotes a word for the shell the agent runs the helper in,
// when it holds anything a shell reads.
func shellQuote(word string) string {
	plain := word != "" && strings.IndexFunc(word, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("@%+=:,./_-", r))
	}) < 0
	if plain {
		return word
	}
	return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
}

// Follow makes the MCPs installed into the local agent follow the active
// account and tenant: login.AfterSwitch calls it with the kubeconfig's new
// current context. It removes from the agent the entries airo added for
// other contexts and adds those recorded for this one. A switch never
// fails because of it: what goes wrong is a note on errOut.
func Follow(errOut io.Writer) {
	login.AfterSwitch = func(active string) {
		st, err := loadState()
		if err != nil {
			fmt.Fprintf(errOut, "The installed MCPs were not updated: %v\n", err)
			return
		}
		if err := follow(context.Background(), errOut, st, newAgent(), active); err != nil {
			fmt.Fprintf(errOut, "The installed MCPs were not updated: %v\n", err)
		}
	}
}

// follow touches only entries the state records, and the agent only when
// an entry has to change.
func follow(ctx context.Context, errOut io.Writer, st *state, agent localAgent, active string) error {
	var remove, add []*installed
	for i := range st.Installed {
		switch e := &st.Installed[i]; {
		case e.Added && e.Context != active:
			remove = append(remove, e)
		case !e.Added && e.Context == active:
			add = append(add, e)
		}
	}
	if len(remove)+len(add) == 0 || !agent.Available() {
		return nil
	}
	changed := false
	defer func() {
		if changed {
			if err := st.save(); err != nil {
				fmt.Fprintf(errOut, "The installed MCPs were not recorded: %v\n", err)
			}
		}
	}()
	for _, e := range remove {
		if err := agent.Remove(ctx, e.Name); err != nil {
			return err
		}
		e.Added, changed = false, true
		fmt.Fprintf(errOut, "Removed %q from %s: it is installed for another account or tenant.\n", e.Name, agentName)
	}
	for _, e := range add {
		if st.added(e.Name) != nil {
			// Two projects of the tenant have an MCP of this name, and
			// the agent holds the other.
			continue
		}
		def, err := definition(*e)
		if err != nil {
			return err
		}
		if err := agent.Add(ctx, e.Name, def); err != nil {
			return err
		}
		e.Added, changed = true, true
		fmt.Fprintf(errOut, "Added %q to %s.\n", e.Name, agentName)
	}
	return nil
}
