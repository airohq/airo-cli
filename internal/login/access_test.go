package login

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// rotatingIssuer is an identity provider whose refresh token rotates: each
// refresh gives a new one, and the old one is refused from then on. It
// counts the requests to its token endpoint.
type rotatingIssuer struct {
	*httptest.Server
	mu       sync.Mutex
	refresh  string
	requests atomic.Int32
	// lifetime is the access tokens' expires_in, in seconds.
	lifetime int
}

func newRotatingIssuer(t *testing.T, refresh string) *rotatingIssuer {
	i := &rotatingIssuer{refresh: refresh, lifetime: 3600}
	i.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			fmt.Fprintf(w, `{"device_authorization_endpoint":"%s/device","token_endpoint":"%s/token"}`, i.URL, i.URL)
		case "/token":
			n := i.requests.Add(1)
			i.mu.Lock()
			defer i.mu.Unlock()
			if r.URL.RawQuery != "" {
				t.Errorf("the token request has a query: nothing of it belongs in a URL")
			}
			if r.FormValue("grant_type") != "refresh_token" || r.FormValue("client_id") != "abc" || r.FormValue("refresh_token") != i.refresh {
				w.WriteHeader(http.StatusForbidden)
				fmt.Fprint(w, `{"error":"invalid_grant","error_description":"Unknown or invalid refresh token."}`)
				return
			}
			if r.FormValue("audience") == "https://refused.example.com/" {
				w.WriteHeader(http.StatusForbidden)
				fmt.Fprint(w, `{"error":"access_denied","error_description":"The refresh token is not for this API."}`)
				return
			}
			i.refresh = fmt.Sprintf("refresh-%d", n)
			fmt.Fprintf(w, `{"access_token":"access-%d for %s %s","expires_in":%d,"refresh_token":"%s","id_token":"%s"}`,
				n, r.FormValue("audience"), r.FormValue("scope"), i.lifetime, i.refresh, jwt(time.Now().Add(time.Hour)))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(i.Close)
	return i
}

// signedIn returns a sign-in at the issuer with refresh as its cached
// refresh token, in a cache directory of the test's own.
func signedIn(t *testing.T, i *rotatingIssuer, refresh string) (oidc, string) {
	t.Helper()
	// os.UserCacheDir reads these.
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CACHE_HOME", dir)
	o := oidc{issuer: i.URL, clientID: "abc"}
	path, err := o.cachePath()
	if err != nil {
		t.Fatal(err)
	}
	if err := save(path, tokens{IDToken: jwt(time.Now().Add(time.Hour)), RefreshToken: refresh}); err != nil {
		t.Fatal(err)
	}
	return o, path
}

const mcpAudience = "https://mcp.example.com/"

// A refresh saves the new refresh token, and the next call is served from
// the cache without a request.
func TestAccessTokenSavesTheRotationAndUsesTheCache(t *testing.T) {
	i := newRotatingIssuer(t, "refresh-0")
	o, path := signedIn(t, i, "refresh-0")

	got, err := o.accessToken(t.Context(), mcpAudience, "mcp")
	if err != nil || got != "access-1 for "+mcpAudience+" mcp" {
		t.Fatalf("accessToken = %q, %v", got, err)
	}
	cached := load(path)
	if cached.RefreshToken != "refresh-1" {
		t.Errorf("cached refresh token = %q, want the new one", cached.RefreshToken)
	}
	if cached.IDToken == "" {
		t.Error("the ID token left the cache")
	}

	again, err := o.accessToken(t.Context(), mcpAudience, "mcp")
	if err != nil || again != got {
		t.Fatalf("second accessToken = %q, %v; want the cached one", again, err)
	}
	if n := i.requests.Load(); n != 1 {
		t.Errorf("%d token requests, want 1: a cached token needs none", n)
	}

	// Another API has its own token, from the rotated refresh token.
	other, err := o.accessToken(t.Context(), "https://login.example.com/me/", "read:me")
	if err != nil || !strings.HasPrefix(other, "access-2 for https://login.example.com/me/ read:me") {
		t.Fatalf("accessToken for another API = %q, %v", other, err)
	}
	if got := load(path); got.RefreshToken != "refresh-2" || len(got.Access) != 2 {
		t.Errorf("cache = refresh %q with %d access tokens, want refresh-2 with 2", got.RefreshToken, len(got.Access))
	}
}

// A token that is about to expire is fetched again.
func TestAccessTokenRefreshesBeforeExpiry(t *testing.T) {
	i := newRotatingIssuer(t, "refresh-0")
	i.lifetime = int(expirySkew.Seconds()) - 1
	o, _ := signedIn(t, i, "refresh-0")
	for range 2 {
		if _, err := o.accessToken(t.Context(), mcpAudience, "mcp"); err != nil {
			t.Fatal(err)
		}
	}
	if n := i.requests.Load(); n != 2 {
		t.Errorf("%d token requests, want 2: the first token was about to expire", n)
	}
}

// An agent starts several MCP servers at once. One caller refreshes, and
// the others read what it saved: a second use of the refresh token would
// be refused.
func TestAccessTokenWithConcurrentCallers(t *testing.T) {
	i := newRotatingIssuer(t, "refresh-0")
	o, path := signedIn(t, i, "refresh-0")
	const callers = 12
	results := make([]string, callers)
	errs := make([]error, callers)
	var wg sync.WaitGroup
	for n := range callers {
		wg.Go(func() {
			results[n], errs[n] = o.accessToken(context.Background(), mcpAudience, "mcp")
		})
	}
	wg.Wait()
	for n := range callers {
		if errs[n] != nil || results[n] != results[0] {
			t.Errorf("caller %d: %q, %v; want %q", n, results[n], errs[n], results[0])
		}
	}
	if n := i.requests.Load(); n != 1 {
		t.Errorf("%d token requests, want 1", n)
	}
	if got := load(path).RefreshToken; got != "refresh-1" {
		t.Errorf("cached refresh token = %q, want refresh-1", got)
	}
}

// kubectl's credential plugin shares the refresh token: it refreshes under
// the same lock, and keeps the access tokens.
func TestIDTokenRefreshKeepsTheAccessTokens(t *testing.T) {
	i := newRotatingIssuer(t, "refresh-0")
	o, path := signedIn(t, i, "refresh-0")
	access, err := o.accessToken(t.Context(), mcpAudience, "mcp")
	if err != nil {
		t.Fatal(err)
	}
	cached := load(path)
	cached.IDToken = jwt(time.Now().Add(-time.Minute))
	if err := save(path, cached); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			if _, _, err := o.token(context.Background(), nil); err != nil {
				t.Errorf("token: %v", err)
			}
		})
	}
	wg.Wait()
	if n := i.requests.Load(); n != 2 {
		t.Errorf("%d token requests, want 2: one for the access token and one for the ID token", n)
	}
	if got, err := o.accessToken(t.Context(), mcpAudience, "mcp"); err != nil || got != access {
		t.Errorf("accessToken after the ID token's refresh = %q, %v; want the cached %q", got, err, access)
	}
}

// A sign-in from before the platform allowed the API cannot fetch a token
// for it. The error says what to do, and holds no token.
func TestAccessTokenRefused(t *testing.T) {
	i := newRotatingIssuer(t, "refresh-0")
	o, path := signedIn(t, i, "refresh-0")
	_, err := o.accessToken(t.Context(), "https://refused.example.com/", "mcp")
	if err == nil || !strings.Contains(err.Error(), "`airo login`") || !strings.Contains(err.Error(), "access_denied") {
		t.Fatalf("accessToken = %v, want a refusal that names airo login", err)
	}
	if strings.Contains(err.Error(), "refresh-0") {
		t.Errorf("the error holds the refresh token: %v", err)
	}
	if got := load(path).RefreshToken; got != "refresh-0" {
		t.Errorf("cached refresh token = %q, want it kept", got)
	}

	// Without a refresh token there is nothing to ask with.
	if err := save(path, tokens{}); err != nil {
		t.Fatal(err)
	}
	before := i.requests.Load()
	if _, err := o.accessToken(t.Context(), mcpAudience, "mcp"); !errors.Is(err, errSignInNeeded) {
		t.Errorf("accessToken without a refresh token = %v, want %v", err, errSignInNeeded)
	}
	if i.requests.Load() != before {
		t.Error("asked the identity provider without a refresh token")
	}
}

// A caller with a deadline, such as an agent's helper, gives up on a lock
// another process holds.
func TestLockFileGivesUpAtTheDeadline(t *testing.T) {
	path := t.TempDir() + "/tokens.json"
	unlock, err := lockFile(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*lockRetry)
	defer cancel()
	if _, err := lockFile(ctx, path); err == nil {
		t.Fatal("took a lock that is held")
	}
	unlock()
	again, err := lockFile(t.Context(), path)
	if err != nil {
		t.Fatalf("lock after release: %v", err)
	}
	again()
}
