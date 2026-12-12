// Package myaccount links a person's account at an external service, such
// as GitHub, to their sign-in at the platform's identity provider, which
// then keeps the person's token for that service. It speaks Auth0's My
// Account API (connected accounts, v1).
//
// This package is the one place in airo that knows an identity provider's
// convention: the API's address is the issuer's with "me/" added, where
// everything else airo calls comes from the kubeconfig or the cluster
// (DESIGN.md#apis). Another provider needs another package like this one.
package myaccount

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/airohq/airo-cli/internal/ui"
)

// Scopes are what an access token for the API needs for the calls below.
const Scopes = "create:me:connected_accounts read:me:connected_accounts delete:me:connected_accounts"

// Redirect is where the browser returns after the person approved. The
// identity provider allows this exact address, so the port is fixed.
const Redirect = "http://127.0.0.1:8976/callback"

// linkTimeout is how long Link waits for the person in the browser.
const linkTimeout = 5 * time.Minute

// Audience is the API's address and what its access token must be for:
// the issuer's address with "me/".
func Audience(issuer string) string {
	return strings.TrimSuffix(issuer, "/") + "/me/"
}

// Account is a person's linked account at a service.
type Account struct {
	ID string `json:"id"`
	// Connection is the identity provider's name for the service.
	Connection string `json:"connection"`
}

// Client calls the API as the signed-in person.
type Client struct {
	// Base is the API's address, as Audience gives it.
	Base string
	// Token returns the person's access token for the API.
	Token func(context.Context) (string, error)

	// Set by tests: the address the browser returns to, how to open the
	// browser, and the HTTP client.
	redirect string
	open     func(string)
	http     *http.Client
}

// New returns a client for the API of the issuer. token returns an access
// token for Audience(issuer) with Scopes.
func New(issuer string, token func(context.Context) (string, error)) *Client {
	return &Client{Base: Audience(issuer), Token: token}
}

// Accounts lists the person's linked accounts.
func (c *Client) Accounts(ctx context.Context) ([]Account, error) {
	var found struct {
		Accounts []Account `json:"accounts"`
	}
	if err := c.call(ctx, http.MethodGet, "v1/connected-accounts/accounts", nil, &found); err != nil {
		return nil, err
	}
	return found.Accounts, nil
}

// Remove removes one linked account.
func (c *Client) Remove(ctx context.Context, id string) error {
	return c.call(ctx, http.MethodDelete, "v1/connected-accounts/accounts/"+url.PathEscape(id), nil, nil)
}

// Link links the person's account at the service that connection names.
// It prints the page to open on out and opens it in the browser, waits
// until the person has approved there, and completes the link.
func (c *Client) Link(ctx context.Context, out io.Writer, connection string) error {
	redirect := c.redirect
	if redirect == "" {
		redirect = Redirect
	}
	verifier, challenge := pkce()
	state := random(16)
	// Listen before the browser opens, so the return finds the server.
	callback, err := listen(redirect)
	if err != nil {
		return err
	}
	defer callback.close()

	var started struct {
		AuthSession   string `json:"auth_session"`
		ConnectURI    string `json:"connect_uri"`
		ConnectParams struct {
			Ticket string `json:"ticket"`
		} `json:"connect_params"`
	}
	if err := c.call(ctx, http.MethodPost, "v1/connected-accounts/connect", map[string]string{
		"connection":            connection,
		"redirect_uri":          redirect,
		"state":                 state,
		"code_challenge":        challenge,
		"code_challenge_method": "S256",
	}, &started); err != nil {
		return err
	}
	if started.ConnectURI == "" || started.ConnectParams.Ticket == "" || started.AuthSession == "" {
		return errors.New("the identity provider gave no page to approve the link on")
	}
	page := started.ConnectURI + "?ticket=" + url.QueryEscape(started.ConnectParams.Ticket)
	if !ui.WebPage(page) {
		return errors.New("the identity provider's page to approve the link on is not an https address")
	}
	fmt.Fprintf(out, "Open %s\nand approve the link in the browser.\n", page)
	open := c.open
	if open == nil {
		open = ui.OpenBrowser
	}
	open(page)

	waiting, cancel := context.WithTimeout(ctx, linkTimeout)
	defer cancel()
	var params url.Values
	select {
	case params = <-callback.params:
	case <-waiting.Done():
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("nobody approved the link in the browser within %s", linkTimeout)
	}
	code := params.Get("connect_code")
	if code == "" || params.Get("state") != state {
		why := ui.Text(strings.TrimSpace(params.Get("error") + " " + params.Get("error_description")))
		switch {
		case why != "":
		case code == "":
			why = "the browser returned without a code"
		default:
			// A page other than the provider's called the listener.
			why = "the browser returned without this link's state"
		}
		return fmt.Errorf("the account was not linked: %s", why)
	}
	return c.call(ctx, http.MethodPost, "v1/connected-accounts/complete", map[string]string{
		"auth_session":  started.AuthSession,
		"connect_code":  code,
		"redirect_uri":  redirect,
		"code_verifier": verifier,
	}, nil)
}

// call sends one request with the person's token, and reads the answer
// into out when out is not nil.
func (c *Client) call(ctx context.Context, method, path string, body, out any) error {
	// The call carries the person's token (DESIGN.md#apis).
	if !ui.WebPage(c.Base) {
		return fmt.Errorf("the identity provider's address %s is not https", c.Base)
	}
	token, err := c.Token(ctx)
	if err != nil {
		return err
	}
	var data io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return err
		}
		data = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.Base+path, data)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	client := c.http
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	answer, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("%s %s%s: %s%s", method, c.Base, path, resp.Status, problem(answer))
	}
	if out == nil || len(answer) == 0 {
		return nil
	}
	if err := json.Unmarshal(answer, out); err != nil {
		return fmt.Errorf("%s %s%s: the answer is not JSON", method, c.Base, path)
	}
	return nil
}

// problem reads what a refusal says (RFC 9457's title and detail, or
// OAuth's error and error_description), for the end of an error.
func problem(body []byte) string {
	var p struct {
		Title       string `json:"title"`
		Detail      string `json:"detail"`
		Error       string `json:"error"`
		Description string `json:"error_description"`
	}
	_ = json.Unmarshal(body, &p)
	var parts []string
	for _, s := range []string{p.Title, p.Detail, p.Error, p.Description} {
		if s != "" {
			parts = append(parts, ui.Text(s))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return ": " + strings.Join(parts, ": ")
}

// pkce returns a code verifier and its S256 challenge (RFC 7636).
func pkce() (verifier, challenge string) {
	verifier = random(48)
	sum := sha256.Sum256([]byte(verifier))
	return verifier, base64.RawURLEncoding.EncodeToString(sum[:])
}

func random(n int) string {
	b := make([]byte, n)
	// crypto/rand.Read never fails.
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// fragmentPage sends the browser back with the URL's fragment as a query.
// The identity provider may return its code in the fragment, which a
// server never sees.
const fragmentPage = `<!doctype html><meta charset="utf-8"><script>
if (location.hash.length > 1) location.replace(location.pathname + "?" + location.hash.slice(1));
else document.write("No parameters in the callback. Check the terminal.");
</script>`

// callback is the local server the browser returns to.
type callback struct {
	params chan url.Values
	server *http.Server
}

// listen serves the redirect address on this machine.
func listen(redirect string) (*callback, error) {
	u, err := url.Parse(redirect)
	if err != nil {
		return nil, err
	}
	l, err := net.Listen("tcp", u.Host)
	if err != nil {
		return nil, fmt.Errorf("the link needs %s on this machine for the browser's return: %w", u.Host, err)
	}
	cb := &callback{params: make(chan url.Values, 1)}
	mux := http.NewServeMux()
	mux.HandleFunc(u.Path, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		params := r.URL.Query()
		if len(params) == 0 {
			io.WriteString(w, fragmentPage)
			return
		}
		select {
		case cb.params <- params:
		default:
		}
		io.WriteString(w, "Done. You can close this tab and go back to the terminal.")
	})
	cb.server = &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = cb.server.Serve(l) }()
	return cb, nil
}

func (cb *callback) close() {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_ = cb.server.Shutdown(ctx)
}
