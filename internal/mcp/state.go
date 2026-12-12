package mcp

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

// installed is one MCP that airo added to the local agent's configuration.
type installed struct {
	// Context is the kubeconfig context of the account and tenant it was
	// installed for.
	Context string `json:"context"`
	Project string `json:"project"`
	Name    string `json:"name"`
	URL     string `json:"url"`
	// Audience is what the access token for the URL must be for.
	Audience string `json:"audience"`
	// Kubeconfig is the --kubeconfig the install ran with, or empty.
	Kubeconfig string `json:"kubeconfig,omitempty"`
	// Added: the agent's configuration holds the entry now. It is false
	// while another account or tenant is the active one.
	Added bool `json:"added"`
}

// state is the file with what airo installed on this machine. airo changes
// only the entries of the agent's configuration that are recorded here.
type state struct {
	path      string
	Installed []installed `json:"installed"`
}

// statePath is the state file, in the user's configuration directory. A
// variable so that a test keeps its own.
var statePath = func() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "airo", "mcp.json"), nil
}

// loadState reads the state file. A missing file is an empty state.
func loadState() (*state, error) {
	path, err := statePath()
	if err != nil {
		return nil, err
	}
	s := &state{path: path}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, s); err != nil {
		return nil, errors.New(path + " is not valid JSON: fix or remove it")
	}
	return s, nil
}

func (s *state) save() error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	// Written whole and then renamed, so a crash or a second airo never
	// leaves half a file, and airo keeps knowing which entries are its own.
	tmp, err := os.CreateTemp(filepath.Dir(s.path), filepath.Base(s.path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), s.path)
}

// find returns the entry of the MCP name in the project, installed for the
// context, or nil.
func (s *state) find(context, project, name string) *installed {
	for i := range s.Installed {
		if e := &s.Installed[i]; e.Context == context && e.Project == project && e.Name == name {
			return e
		}
	}
	return nil
}

// added returns the entry under name that the agent's configuration holds
// now, of any context and project, or nil. The agent knows an MCP by its
// name alone.
func (s *state) added(name string) *installed {
	for i := range s.Installed {
		if e := &s.Installed[i]; e.Name == name && e.Added {
			return e
		}
	}
	return nil
}

// remove drops the entries that match.
func (s *state) remove(match func(installed) bool) {
	kept := s.Installed[:0]
	for _, e := range s.Installed {
		if !match(e) {
			kept = append(kept, e)
		}
	}
	s.Installed = kept
}
