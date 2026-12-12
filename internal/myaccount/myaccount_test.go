package myaccount

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestAudience(t *testing.T) {
	for _, issuer := range []string{"https://login.example.com/", "https://login.example.com"} {
		if got := Audience(issuer); got != "https://login.example.com/me/" {
			t.Errorf("Audience(%q) = %q", issuer, got)
		}
	}
}

// provider is an identity provider's My Account API. It records each
// request's method and path, and the JSON body of the last one.
type provider struct {
	*httptest.Server
	calls []string
	body  map[string]string
	// answer returns the status and body for a request.
	answer func(call string) (int, string)
}

func newProvider(t *testing.T) (*provider, *Client) {
	p := &provider{}
	p.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer person-token" {
			t.Errorf("%s %s: Authorization = %q", r.Method, r.URL.Path, got)
		}
		if r.URL.RawQuery != "" {
			t.Errorf("%s %s has a query %q", r.Method, r.URL.Path, r.URL.RawQuery)
		}
		call := r.Method + " " + r.URL.Path
		p.calls = append(p.calls, call)
		p.body = nil
		if data, _ := io.ReadAll(r.Body); len(data) > 0 {
			if err := json.Unmarshal(data, &p.body); err != nil {
				t.Errorf("%s: body %s: %v", call, data, err)
			}
		}
		status, body := p.answer(call)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		io.WriteString(w, body)
	}))
	t.Cleanup(p.Close)
	c := New(p.URL, func(context.Context) (string, error) { return "person-token", nil })
	c.http = p.Client()
	return p, c
}

func TestAccountsAndRemove(t *testing.T) {
	p, c := newProvider(t)
	p.answer = func(call string) (int, string) {
		if strings.HasPrefix(call, "DELETE ") {
			return http.StatusNoContent, ""
		}
		return http.StatusOK, `{"accounts":[{"id":"ca_1","connection":"github","scopes":["repo"]},{"id":"ca_2","connection":"slack"}]}`
	}
	got, err := c.Accounts(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := []Account{{ID: "ca_1", Connection: "github"}, {ID: "ca_2", Connection: "slack"}}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("Accounts = %+v, want %+v", got, want)
	}
	if err := c.Remove(t.Context(), "ca_1"); err != nil {
		t.Fatal(err)
	}
	wantCalls := "GET /me/v1/connected-accounts/accounts, DELETE /me/v1/connected-accounts/accounts/ca_1"
	if got := strings.Join(p.calls, ", "); got != wantCalls {
		t.Errorf("calls = %s, want %s", got, wantCalls)
	}
}

func TestRefusalIsExplained(t *testing.T) {
	p, c := newProvider(t)
	p.answer = func(string) (int, string) {
		return http.StatusForbidden, `{"title":"Forbidden","detail":"Insufficient scope"}`
	}
	_, err := c.Accounts(t.Context())
	if err == nil || !strings.Contains(err.Error(), "403") || !strings.Contains(err.Error(), "Insufficient scope") {
		t.Errorf("Accounts = %v, want the status and the detail", err)
	}
	if strings.Contains(err.Error(), "person-token") {
		t.Errorf("the error holds the token: %v", err)
	}
}

// The call carries the person's token, so it goes to https only.
func TestPlainHTTPIsRefused(t *testing.T) {
	asked := false
	c := New("http://login.example.com/", func(context.Context) (string, error) {
		asked = true
		return "person-token", nil
	})
	if _, err := c.Accounts(t.Context()); err == nil || !strings.Contains(err.Error(), "not https") {
		t.Errorf("Accounts = %v, want a refusal of http", err)
	}
	if asked {
		t.Error("fetched a token for an address that is not https")
	}
}

// freeRedirect is a callback address on a port that is free now, for a
// test's own server.
func freeRedirect(t *testing.T) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return "http://" + l.Addr().String() + "/callback"
}

// The browser is a function that returns to the callback as the identity
// provider's page would.
func TestLink(t *testing.T) {
	p, c := newProvider(t)
	c.redirect = freeRedirect(t)
	var connect map[string]string
	p.answer = func(call string) (int, string) {
		switch call {
		case "POST /me/v1/connected-accounts/connect":
			connect = p.body
			return http.StatusCreated, fmt.Sprintf(`{"auth_session":"session-1","connect_uri":"%s/connect","connect_params":{"ticket":"ticket 1"},"expires_in":300}`, p.URL)
		case "POST /me/v1/connected-accounts/complete":
			return http.StatusCreated, `{"id":"ca_1","connection":"github"}`
		}
		return http.StatusNotFound, ""
	}
	var opened, fragmentPageBody string
	c.open = func(page string) {
		opened = page
		// The provider returns its code in the fragment first: the page
		// then sends it as a query.
		resp, err := http.Get(c.redirect)
		if err != nil {
			t.Error(err)
			return
		}
		data, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		fragmentPageBody = string(data)
		resp, err = http.Get(c.redirect + "?" + url.Values{"connect_code": {"code-1"}, "state": {connect["state"]}}.Encode())
		if err != nil {
			t.Error(err)
			return
		}
		resp.Body.Close()
	}
	var out bytes.Buffer
	if err := c.Link(t.Context(), &out, "github"); err != nil {
		t.Fatal(err)
	}
	if want := p.URL + "/connect?ticket=ticket+1"; opened != want || !strings.Contains(out.String(), want) {
		t.Errorf("opened %q and printed %q, want %q in both", opened, &out, want)
	}
	if !strings.Contains(fragmentPageBody, "location.hash") {
		t.Errorf("a return without parameters got %q, want the page that sends the fragment", fragmentPageBody)
	}
	if connect["connection"] != "github" || connect["redirect_uri"] != c.redirect || connect["code_challenge_method"] != "S256" || connect["state"] == "" {
		t.Errorf("connect body = %v", connect)
	}
	done := p.body
	if done["auth_session"] != "session-1" || done["connect_code"] != "code-1" || done["redirect_uri"] != c.redirect {
		t.Errorf("complete body = %v", done)
	}
	sum := sha256.Sum256([]byte(done["code_verifier"]))
	if base64.RawURLEncoding.EncodeToString(sum[:]) != connect["code_challenge"] {
		t.Errorf("the verifier %q does not match the challenge %q", done["code_verifier"], connect["code_challenge"])
	}
}

func TestLinkRefusedInTheBrowser(t *testing.T) {
	for name, query := range map[string]url.Values{
		"denied":      {"error": {"access_denied"}, "error_description": {"The person said no"}},
		"wrong state": {"connect_code": {"code-1"}, "state": {"someone-else"}},
		"no state":    {"connect_code": {"code-1"}},
	} {
		t.Run(name, func(t *testing.T) {
			p, c := newProvider(t)
			c.redirect = freeRedirect(t)
			p.answer = func(string) (int, string) {
				return http.StatusCreated, fmt.Sprintf(`{"auth_session":"session-1","connect_uri":"%s/connect","connect_params":{"ticket":"t"}}`, p.URL)
			}
			c.open = func(string) {
				if resp, err := http.Get(c.redirect + "?" + query.Encode()); err == nil {
					resp.Body.Close()
				}
			}
			err := c.Link(t.Context(), io.Discard, "github")
			if err == nil || !strings.Contains(err.Error(), "not linked") {
				t.Fatalf("Link = %v, want a refusal", err)
			}
			if len(p.calls) != 1 {
				t.Errorf("calls = %v, want no complete after a refusal", p.calls)
			}
		})
	}
}

// A page that is not a web page, such as a file, is never opened.
func TestLinkOpensOnlyAWebPage(t *testing.T) {
	p, c := newProvider(t)
	c.redirect = freeRedirect(t)
	p.answer = func(string) (int, string) {
		return http.StatusCreated, `{"auth_session":"session-1","connect_uri":"file:///etc/passwd","connect_params":{"ticket":"t"}}`
	}
	c.open = func(page string) { t.Errorf("opened %s", page) }
	if err := c.Link(t.Context(), io.Discard, "github"); err == nil {
		t.Fatal("Link opened a page that is not https")
	}
}
