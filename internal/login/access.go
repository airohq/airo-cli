package login

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

// AfterSwitch is called with the kubeconfig's new current context, or an
// empty name for none, after airo login, account, tenant, context or logout
// changed it. What follows the active account and tenant on this machine,
// such as the MCPs installed into a local agent, hooks in here. It does
// nothing by default.
var AfterSwitch = func(context string) {}

// SignIn is one account's sign-in at the platform's identity provider, for
// a command that calls an API other than the Kubernetes API as that person.
type SignIn struct {
	o oidc
}

// SignInOf returns the sign-in of the kubeconfig's context name.
func SignInOf(cfg *clientcmdapi.Config, name string) (SignIn, error) {
	o, err := oidcOf(cfg, name)
	if err != nil {
		return SignIn{}, contextError(name, err)
	}
	return SignIn{o}, nil
}

// Issuer is the identity provider's address, ending in a slash.
func (s SignIn) Issuer() string {
	return strings.TrimSuffix(s.o.issuer, "/") + "/"
}

// AccessToken returns an access token for the API that audience names, with
// the scopes in scope: the cached one, or a new one from the sign-in's
// refresh token. It never starts a sign-in, so it is safe where nobody can
// answer, such as in a helper another program runs.
func (s SignIn) AccessToken(ctx context.Context, audience, scope string) (string, error) {
	return s.o.accessToken(ctx, audience, scope)
}

// accessToken is a cached access token for one API.
type accessToken struct {
	Token  string    `json:"token"`
	Expiry time.Time `json:"expiry"`
}

// access returns the cached access token under key while it is valid.
func (t tokens) access(key string) (string, bool) {
	a, ok := t.Access[key]
	if !ok || a.Token == "" || time.Until(a.Expiry) <= expirySkew {
		return "", false
	}
	return a.Token, true
}

func (o oidc) accessToken(ctx context.Context, audience, scope string) (string, error) {
	path, err := o.cachePath()
	if err != nil {
		return "", err
	}
	key := audience + " " + scope
	if token, ok := load(path).access(key); ok {
		return token, nil
	}
	unlock, err := lockFile(ctx, path)
	if err != nil {
		return "", err
	}
	defer unlock()
	// Another process may have fetched it while this one waited.
	cached := load(path)
	if token, ok := cached.access(key); ok {
		return token, nil
	}
	if cached.RefreshToken == "" {
		return "", errSignInNeeded
	}
	cfg, err := o.config(ctx)
	if err != nil {
		return "", err
	}
	answer, err := refreshFor(ctx, cfg.Endpoint.TokenURL, url.Values{
		"grant_type":    {"refresh_token"},
		"client_id":     {o.clientID},
		"refresh_token": {cached.RefreshToken},
		"audience":      {audience},
		"scope":         {scope},
	})
	if err != nil {
		return "", fmt.Errorf("no token for %s: %w", audience, err)
	}
	if answer.RefreshToken != "" {
		cached.RefreshToken = answer.RefreshToken
	}
	// Tokens that have expired leave the cache here.
	kept := map[string]accessToken{}
	for k, a := range cached.Access {
		if time.Now().Before(a.Expiry) {
			kept[k] = a
		}
	}
	if answer.AccessToken != "" {
		kept[key] = accessToken{Token: answer.AccessToken, Expiry: time.Now().Add(time.Duration(answer.ExpiresIn) * time.Second)}
	}
	cached.Access = kept
	// The new refresh token is saved whatever else the answer holds,
	// because the old one ends soon.
	if err := save(path, cached); err != nil {
		return "", err
	}
	if answer.AccessToken == "" {
		return "", fmt.Errorf("no token for %s: the identity provider gave none", audience)
	}
	return answer.AccessToken, nil
}

// tokenAnswer is the token endpoint's answer to a refresh.
type tokenAnswer struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int64  `json:"expires_in"`
}

// refreshFor posts a refresh to the token endpoint (RFC 6749, section 6).
// A refusal names airo login: the refresh token has ended, or it is from
// before the platform let a sign-in fetch tokens for this API.
func refreshFor(ctx context.Context, endpoint string, form url.Values) (tokenAnswer, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return tokenAnswer{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return tokenAnswer{}, fmt.Errorf("the identity provider did not answer: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return tokenAnswer{}, err
	}
	if resp.StatusCode >= 500 {
		return tokenAnswer{}, fmt.Errorf("the identity provider answered %s", resp.Status)
	}
	if resp.StatusCode != http.StatusOK {
		var problem struct {
			Error       string `json:"error"`
			Description string `json:"error_description"`
		}
		_ = json.Unmarshal(body, &problem)
		why := strings.TrimSpace(problem.Error + " " + problem.Description)
		if why == "" {
			why = resp.Status
		}
		return tokenAnswer{}, fmt.Errorf("the identity provider refused the sign-in (%s): sign in again with `airo login`", why)
	}
	var answer tokenAnswer
	if err := json.Unmarshal(body, &answer); err != nil {
		return tokenAnswer{}, errors.New("the identity provider's answer is not JSON")
	}
	return answer, nil
}
