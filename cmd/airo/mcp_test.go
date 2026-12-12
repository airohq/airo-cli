package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

// A local agent runs airo mcp headers at each connection. It prints the
// header and nothing else, asks the identity provider only when the cached
// token has ended, and never asks the cluster.
func TestMCPHeaders(t *testing.T) {
	// os.UserCacheDir reads these.
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", home)

	var refreshes atomic.Int32
	var issuer *httptest.Server
	issuer = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			fmt.Fprintf(w, `{"device_authorization_endpoint":"%s/device","token_endpoint":"%s/token"}`, issuer.URL, issuer.URL)
		case "/token":
			refreshes.Add(1)
			if r.FormValue("refresh_token") != "refresh-0" || r.FormValue("audience") != "https://mcp.example.com/" || r.FormValue("scope") != "mcp" {
				w.WriteHeader(http.StatusForbidden)
				fmt.Fprint(w, `{"error":"invalid_grant"}`)
				return
			}
			fmt.Fprint(w, `{"access_token":"access-1","expires_in":3600,"refresh_token":"refresh-1"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer issuer.Close()

	// The cache of the sign-in, where airo login keeps it. The path is a
	// contract: an installed airo finds the tokens of an older one there.
	cache, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(issuer.URL + "\nabc\nanna@example.com"))
	tokens := filepath.Join(cache, "airo", "tokens-"+hex.EncodeToString(sum[:8])+".json")
	if err := os.MkdirAll(filepath.Dir(tokens), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tokens, []byte(`{"id_token":"","refresh_token":"refresh-0"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg := clientcmdapi.NewConfig()
	// Nothing listens there: the helper must not need the cluster.
	cfg.Clusters["platform"] = &clientcmdapi.Cluster{Server: "https://127.0.0.1:1"}
	cfg.AuthInfos["anna@example.com"] = &clientcmdapi.AuthInfo{Exec: &clientcmdapi.ExecConfig{
		APIVersion: "client.authentication.k8s.io/v1", Command: "airo", InteractiveMode: clientcmdapi.IfAvailableExecInteractiveMode,
		Args: []string{"credential", "--issuer=" + issuer.URL, "--client-id=abc", "--session=anna@example.com"},
	}}
	cfg.AuthInfos["static"] = &clientcmdapi.AuthInfo{Token: "static-token"}
	cfg.Contexts["acme"] = &clientcmdapi.Context{Cluster: "platform", AuthInfo: "anna@example.com", Namespace: "acme-default"}
	cfg.Contexts["other"] = &clientcmdapi.Context{Cluster: "platform", AuthInfo: "static"}
	cfg.CurrentContext = "other"
	config := filepath.Join(t.TempDir(), "config")
	if err := clientcmd.WriteToFile(*cfg, config); err != nil {
		t.Fatal(err)
	}

	headers := func(args ...string) (string, string, error) {
		root := newRoot()
		var out, errOut bytes.Buffer
		root.SetOut(&out)
		root.SetErr(&errOut)
		root.SetIn(strings.NewReader(""))
		root.SetArgs(append([]string{"--kubeconfig", config, "mcp", "headers"}, args...))
		err := root.Execute()
		return out.String(), errOut.String(), err
	}

	for range 2 {
		out, errOut, err := headers("--context", "acme", "--audience", "https://mcp.example.com/")
		if err != nil || out != "{\"Authorization\":\"Bearer access-1\"}\n" || errOut != "" {
			t.Fatalf("headers = %q, stderr %q, %v", out, errOut, err)
		}
	}
	if n := refreshes.Load(); n != 1 {
		t.Errorf("%d token requests for two runs, want 1: the second run has the cached token", n)
	}
	if data, _ := os.ReadFile(tokens); !strings.Contains(string(data), `"refresh_token":"refresh-1"`) {
		t.Errorf("the rotated refresh token was not saved")
	}

	// A failure is an error and no output: an API the sign-in cannot
	// fetch a token for, a context that does not sign in through the
	// platform, and a missing flag.
	for name, tt := range map[string]struct {
		args []string
		want string
	}{
		"refused":         {[]string{"--context", "acme", "--audience", "https://other.example.com/"}, "`airo login`"},
		"no sign-in":      {[]string{"--context", "other", "--audience", "https://mcp.example.com/"}, "does not sign in through the platform"},
		"unknown context": {[]string{"--context", "gone", "--audience", "https://mcp.example.com/"}, "no context"},
		"no audience":     {[]string{"--context", "acme"}, "audience"},
	} {
		out, _, err := headers(tt.args...)
		if err == nil || !strings.Contains(err.Error(), tt.want) || out != "" {
			t.Errorf("%s: headers = %q, %v; want an error with %q and no output", name, out, err, tt.want)
		}
		if err != nil && strings.Contains(err.Error(), "refresh-") {
			t.Errorf("%s: the error holds a token: %v", name, err)
		}
	}
}
