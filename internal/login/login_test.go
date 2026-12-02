package login

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

func jwt(exp time.Time) string {
	payload, _ := json.Marshal(map[string]any{"exp": exp.Unix()})
	return "e30." + base64.RawURLEncoding.EncodeToString(payload) + ".sig"
}

func TestExpiry(t *testing.T) {
	want := time.Now().Add(time.Hour).Truncate(time.Second)
	if got, err := expiry(jwt(want)); err != nil || !got.Equal(want) {
		t.Errorf("expiry = %v, %v; want %v", got, err, want)
	}
	for _, bad := range []string{"", "a.b", "a.!!.c", "e30.e30.sig"} {
		if _, err := expiry(bad); err == nil {
			t.Errorf("expiry(%q) gave no error", bad)
		}
	}
}

func TestOIDCFrom(t *testing.T) {
	want := oidc{issuer: "https://issuer.example/", clientID: "abc"}
	for name, args := range map[string][]string{
		"kubelogin": {"oidc-login", "get-token", "--grant-type=device-code", "--oidc-issuer-url=https://issuer.example/", "--oidc-client-id=abc"},
		"airo":      execUser(want, "").Exec.Args,
	} {
		got, err := oidcFrom(&clientcmdapi.AuthInfo{Exec: &clientcmdapi.ExecConfig{Args: args}})
		if err != nil || got != want {
			t.Errorf("%s: oidcFrom = %+v, %v", name, got, err)
		}
	}
	for name, user := range map[string]*clientcmdapi.AuthInfo{
		"nil":   nil,
		"token": {Token: "x"},
		"other": {Exec: &clientcmdapi.ExecConfig{Args: []string{"get-token"}}},
	} {
		if _, err := oidcFrom(user); err == nil {
			t.Errorf("%s: oidcFrom gave no error", name)
		}
	}
}

func TestDefaultProject(t *testing.T) {
	if got := defaultProject([]string{"system:authenticated", "customer:acme", "customer:other"}); got != "acme-default" {
		t.Errorf("defaultProject = %q", got)
	}
	if got := defaultProject([]string{"platform-admins"}); got != "" {
		t.Errorf("defaultProject = %q, want none for an admin", got)
	}
}

// issuer is an OIDC issuer that answers a refresh with a new ID token.
func issuer(t *testing.T, id string) *httptest.Server {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			fmt.Fprintf(w, `{"device_authorization_endpoint":"%s/device","token_endpoint":"%s/token"}`, srv.URL, srv.URL)
		case "/token":
			if r.FormValue("grant_type") != "refresh_token" || r.FormValue("refresh_token") != "old-refresh" {
				http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
				return
			}
			fmt.Fprintf(w, `{"access_token":"a","token_type":"Bearer","id_token":"%s","refresh_token":"new-refresh"}`, id)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestTokenUsesTheCacheAndRefreshes(t *testing.T) {
	// os.UserCacheDir reads these.
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CACHE_HOME", dir)

	fresh := jwt(time.Now().Add(time.Hour))
	o := oidc{issuer: issuer(t, fresh).URL, clientID: "abc"}
	path, err := o.cachePath()
	if err != nil {
		t.Fatal(err)
	}

	// A valid cached token is returned without asking the issuer.
	valid := jwt(time.Now().Add(30 * time.Minute))
	if err := save(path, tokens{IDToken: valid, RefreshToken: "old-refresh"}); err != nil {
		t.Fatal(err)
	}
	if got, _, err := o.token(context.Background(), &bytes.Buffer{}); err != nil || got != valid {
		t.Fatalf("token = %q, %v; want the cached one", got, err)
	}

	// An expired one is refreshed, and the new refresh token is kept.
	if err := save(path, tokens{IDToken: jwt(time.Now().Add(-time.Minute)), RefreshToken: "old-refresh"}); err != nil {
		t.Fatal(err)
	}
	if got, _, err := o.token(context.Background(), &bytes.Buffer{}); err != nil || got != fresh {
		t.Fatalf("token = %q, %v; want the refreshed one", got, err)
	}
	if got := load(path); got.IDToken != fresh || got.RefreshToken != "new-refresh" {
		t.Errorf("cache = %+v", got)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("cache file mode = %v, %v; want 0600", info.Mode(), err)
	}

	// Without a prompt, as for a shell completion, a refresh still works,
	// and an expired sign-in fails at once instead of starting a new one.
	if err := save(path, tokens{IDToken: jwt(time.Now().Add(-time.Minute)), RefreshToken: "old-refresh"}); err != nil {
		t.Fatal(err)
	}
	if got, _, err := o.token(context.Background(), nil); err != nil || got != fresh {
		t.Fatalf("token without a prompt = %q, %v; want the refreshed one", got, err)
	}
	if err := save(path, tokens{IDToken: jwt(time.Now().Add(-time.Minute))}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := o.token(context.Background(), nil); !errors.Is(err, errSignInNeeded) {
		t.Errorf("token without a prompt or refresh token: %v, want %v", err, errSignInNeeded)
	}
}

func TestChooseLoginTenant(t *testing.T) {
	for _, tt := range []struct {
		saved       string
		memberships []string
		want        string
		wantError   bool
	}{
		{"", nil, "", false},
		{"", []string{"acme"}, "acme", false},
		{"beta", []string{"acme", "beta"}, "beta", false},
		{"removed", []string{"acme"}, "acme", false},
		{"", []string{"acme", "beta"}, "", true},
	} {
		got, err := chooseLoginTenant(context.Background(), nil, &bytes.Buffer{}, tt.saved, tt.memberships)
		if got != tt.want || (err != nil) != tt.wantError {
			t.Errorf("saved %q, memberships %v: got %q, %v", tt.saved, tt.memberships, got, err)
		}
		if tt.wantError && !strings.Contains(err.Error(), "`--tenant NAME`: acme, beta") {
			t.Errorf("missing noninteractive choices: %v", err)
		}
	}
}
