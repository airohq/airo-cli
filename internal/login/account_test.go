package login

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"k8s.io/cli-runtime/pkg/genericclioptions"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

// idToken is an ID token for the person: sub is the issuer's user ID, and
// email is empty for a connection that gives none.
func idToken(sub, email string) string {
	claims := map[string]any{"exp": time.Now().Add(time.Hour).Unix(), "sub": sub}
	if email != "" {
		claims["email"] = email
	}
	payload, _ := json.Marshal(claims)
	return "e30." + base64.RawURLEncoding.EncodeToString(payload) + ".sig"
}

func TestAccountName(t *testing.T) {
	for _, tt := range []struct{ token, want string }{
		{idToken("auth0|1", "anna@example.com"), "anna@example.com"},
		{idToken("github|2", ""), "github|2"},
	} {
		if got, err := accountName(tt.token); err != nil || got != tt.want {
			t.Errorf("accountName = %q, %v; want %q", got, err, tt.want)
		}
	}
	if _, err := accountName("e30.e30.sig"); err == nil {
		t.Error("accountName of a token without a user gave no error")
	}
}

func TestPlatformOf(t *testing.T) {
	all := platform{server: "https://api.example:6443", ca: []byte("ca"), issuer: "https://issuer.example/", clientID: "abc"}

	t.Run("an empty kubeconfig needs the platform's values", func(t *testing.T) {
		_, _, err := platformOf(clientcmdapi.NewConfig(), platform{server: "https://api.example:6443"})
		if err == nil || !strings.Contains(err.Error(), "--issuer, --client-id") || strings.Contains(err.Error(), "--server") {
			t.Errorf("err = %v, want it to name the missing flags only", err)
		}
	})

	t.Run("the first sign-in makes the cluster airo and leaves a local cluster alone", func(t *testing.T) {
		cfg := clientcmdapi.NewConfig()
		cfg.Clusters["local"] = &clientcmdapi.Cluster{Server: "https://127.0.0.1:6443"}
		cfg.AuthInfos["local"] = &clientcmdapi.AuthInfo{Token: "x"}
		cfg.Contexts["local"] = &clientcmdapi.Context{Cluster: "local", AuthInfo: "local"}
		cfg.CurrentContext = "local"

		cluster, o, err := platformOf(cfg, all)
		if err != nil {
			t.Fatal(err)
		}
		if want := (oidc{issuer: "https://issuer.example/", clientID: "abc"}); cluster != "airo" || o != want {
			t.Errorf("platformOf = %q, %+v", cluster, o)
		}
		if got := cfg.Clusters["airo"]; got.Server != all.server || string(got.CertificateAuthorityData) != "ca" {
			t.Errorf("cluster = %+v", got)
		}
		if cfg.Clusters["local"].Server != "https://127.0.0.1:6443" {
			t.Errorf("the local cluster changed")
		}
	})

	t.Run("a later sign-in reuses an account's platform, also from a local cluster", func(t *testing.T) {
		cfg := clientcmdapi.NewConfig()
		cfg.Clusters["airo"] = &clientcmdapi.Cluster{Server: "https://api.example:6443"}
		cfg.AuthInfos["anna@example.com"] = execUser(oidc{issuer: "https://issuer.example/", clientID: "abc", session: "anna@example.com"}, "")
		cfg.Contexts["acme"] = &clientcmdapi.Context{Cluster: "airo", AuthInfo: "anna@example.com"}
		cfg.Clusters["local"] = &clientcmdapi.Cluster{Server: "https://127.0.0.1:6443"}
		cfg.Contexts["local"] = &clientcmdapi.Context{Cluster: "local"}
		cfg.CurrentContext = "local"

		cluster, o, err := platformOf(cfg, platform{})
		if err != nil {
			t.Fatal(err)
		}
		if want := (oidc{issuer: "https://issuer.example/", clientID: "abc"}); cluster != "airo" || o != want {
			t.Errorf("platformOf = %q, %+v; want the account's platform without its session", cluster, o)
		}

		// Another address gets its own cluster entry.
		if cluster, _, err = platformOf(cfg, platform{server: "https://staging.example:6443"}); err != nil || cluster != "staging.example:6443" {
			t.Errorf("platformOf with another server = %q, %v", cluster, err)
		}
		if got := cfg.Clusters["airo"].Server; got != "https://api.example:6443" {
			t.Errorf("the first cluster's server = %q", got)
		}
	})
}

// person is one of the people in TestRunAccounts: who the browser signs in
// as, their groups and the tenants they can read.
type person struct {
	sub, email string
	groups     []string
	reads      []string
}

// Each sign-in adds the account of whoever confirms it, with a context for
// each of its tenants. Accounts and tenants switch on their own, an admin
// without tenants works without one, and logout removes an account.
func TestRunAccounts(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CACHE_HOME", dir)
	t.Setenv("PATH", "") // no browser opens

	admin := &person{sub: "github|1", reads: []string{"acme", "beta", "gamma"}}
	anna := &person{sub: "auth0|2", email: "anna@example.com", groups: []string{"customer:acme", "customer:beta"}, reads: []string{"acme", "beta"}}
	bob := &person{sub: "auth0|3", email: "bob@example.com", groups: []string{"customer:gamma"}, reads: []string{"gamma"}}
	people := map[string]*person{}
	browser := admin // who confirms the next sign-in

	var idp *httptest.Server
	idp = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			fmt.Fprintf(w, `{"device_authorization_endpoint":"%s/device","token_endpoint":"%s/token"}`, idp.URL, idp.URL)
		case "/device":
			fmt.Fprintf(w, `{"device_code":"d","user_code":"ABCD","verification_uri":"%s/activate","interval":1}`, idp.URL)
		case "/token":
			id := idToken(browser.sub, browser.email)
			people[id] = browser
			fmt.Fprintf(w, `{"access_token":"a","token_type":"Bearer","id_token":"%s","refresh_token":"r"}`, id)
		}
	}))
	t.Cleanup(idp.Close)

	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		who := people[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
		if who == nil {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if tenant, ok := strings.CutPrefix(r.URL.Path, "/apis/capsule.clastix.io/v1beta2/tenants/"); ok {
			if !slices.Contains(who.reads, tenant) {
				w.WriteHeader(http.StatusForbidden)
				fmt.Fprint(w, `{"apiVersion":"v1","kind":"Status","status":"Failure","reason":"Forbidden","code":403}`)
				return
			}
			fmt.Fprintf(w, `{"apiVersion":"capsule.clastix.io/v1beta2","kind":"Tenant","metadata":{"name":%q}}`, tenant)
			return
		}
		if ns, ok := strings.CutPrefix(r.URL.Path, "/api/v1/namespaces/"); ok {
			tenant, _ := strings.CutSuffix(ns, "-default")
			fmt.Fprintf(w, `{"apiVersion":"v1","kind":"Namespace","metadata":{"name":%q,"labels":{"capsule.clastix.io/tenant":%q}}}`, ns, tenant)
			return
		}
		groups, _ := json.Marshal(who.groups)
		fmt.Fprintf(w, `{"apiVersion":"authentication.k8s.io/v1","kind":"SelfSubjectReview","status":{"userInfo":{"username":%q,"groups":%s}}}`, who.sub, groups)
	}))
	t.Cleanup(api.Close)

	kubeconfig := filepath.Join(dir, "config")
	name := "" // --name of the next sign-in
	login := func(as *person, account, tenant string, p platform) (string, *clientcmdapi.Config, error) {
		t.Helper()
		browser = as
		flags := genericclioptions.NewConfigFlags(true)
		flags.KubeConfig = &kubeconfig
		flags.AuthInfoName = &account
		var out bytes.Buffer
		err := run(context.Background(), nil, &out, &bytes.Buffer{}, flags, p, name, tenant)
		name = ""
		cfg, _ := clientcmd.LoadFromFile(kubeconfig)
		return out.String(), cfg, err
	}
	access := func() clientcmd.ConfigAccess {
		flags := genericclioptions.NewConfigFlags(true)
		flags.KubeConfig = &kubeconfig
		return flags.ToRawKubeConfigLoader().ConfigAccess()
	}
	where := func(cfg *clientcmdapi.Config) string {
		c := cfg.Contexts[cfg.CurrentContext]
		tenant, _ := storedTenant(c)
		return fmt.Sprintf("%s %s/%s/%s", cfg.CurrentContext, c.AuthInfo, tenant, c.Namespace)
	}

	// The admin signs in first through GitHub: no email, no tenants.
	out, cfg, err := login(admin, "", "", platform{server: api.URL, issuer: idp.URL, clientID: "abc"})
	if err != nil {
		t.Fatal(err)
	}
	if got := where(cfg); got != "github|1 github|1//" || !strings.Contains(out, "Signed in as github|1") {
		t.Errorf("admin's first login: %s\n%s", got, out)
	}

	// A consultant's first account has two tenants, and no terminal to
	// choose in.
	if _, _, err = login(anna, "", "", platform{}); err == nil || !strings.Contains(err.Error(), "`--tenant NAME`: acme, beta") {
		t.Fatalf("login without a choice: %v", err)
	}
	out, cfg, err = login(anna, "", "beta", platform{})
	if err != nil {
		t.Fatal(err)
	}
	if got := where(cfg); got != "beta anna@example.com/beta/beta-default" {
		t.Errorf("anna's login: %s", got)
	}
	if got := cfg.Contexts["acme"]; got == nil || got.AuthInfo != "anna@example.com" || got.Namespace != "acme-default" {
		t.Errorf("anna's acme = %+v", got)
	}
	if !strings.Contains(out, "Your tenants: acme, beta") || !strings.Contains(out, "Your accounts: anna@example.com, github|1") {
		t.Errorf("anna's login output:\n%s", out)
	}

	// The consultant's second account.
	if _, cfg, err = login(bob, "", "", platform{}); err != nil || where(cfg) != "gamma bob@example.com/gamma/gamma-default" {
		t.Fatalf("bob's login: %s, %v", where(cfg), err)
	}

	// Signing in again as an account keeps its last tenant without a
	// terminal, and --account refuses someone else in the browser.
	if _, cfg, err = login(anna, "", "", platform{}); err != nil || where(cfg) != "beta anna@example.com/beta/beta-default" {
		t.Errorf("anna again: %s, %v", where(cfg), err)
	}
	if _, _, err = login(anna, "bob@example.com", "", platform{}); err == nil || !strings.Contains(err.Error(), "signed in as anna@example.com, not bob@example.com") {
		t.Errorf("login --account bob as anna: %v", err)
	}

	// Switching the account returns to its last tenant.
	var sw bytes.Buffer
	previous := previousStore{path: filepath.Join(t.TempDir(), "previous-account")}
	if err := switchAccount(&sw, access(), previous, "-", nil); err == nil || !strings.Contains(err.Error(), "no previous account") {
		t.Errorf("switch back before any switch: %v", err)
	}
	if err := switchAccount(&sw, access(), previous, "bob@example.com", nil); err != nil || sw.String() != "Account: bob@example.com\nTenant:  gamma\nProject: gamma-default\n" {
		t.Errorf("switch to bob: %v\n%s", err, sw.String())
	}
	if err := switchAccount(&sw, access(), previous, "github|1", nil); err != nil {
		t.Fatal(err)
	}
	cfg, _ = clientcmd.LoadFromFile(kubeconfig)
	if got := where(cfg); got != "github|1 github|1//" {
		t.Errorf("switch to the admin: %s", got)
	}
	sw.Reset()
	if err := switchAccount(&sw, access(), previous, "-", nil); err != nil || !strings.HasPrefix(sw.String(), "Account: bob@example.com\n") {
		t.Errorf("switch back to bob: %v\n%s", err, sw.String())
	}
	sw.Reset()
	if err := switchAccount(&sw, access(), previous, "bob@example.com", nil); err != nil || sw.String() != "Already in account bob@example.com\n" {
		t.Errorf("switch to bob again: %v\n%s", err, sw.String())
	}
	if err := switchAccount(&sw, access(), previous, "", nil); err == nil || !strings.Contains(err.Error(), "name the account to switch to: anna@example.com, bob@example.com, github|1") {
		t.Errorf("switch without a name or a terminal: %v", err)
	}
	if err := switchAccount(&sw, access(), previous, "github|1", nil); err != nil {
		t.Fatal(err)
	}

	// The admin opens a tenant that anna's account already has a context for.
	if _, cfg, err = login(admin, "", "acme", platform{}); err != nil || where(cfg) != "acme@github|1 github|1/acme/acme-default" {
		t.Errorf("admin opens acme: %s, %v", where(cfg), err)
	}
	if got := cfg.Contexts["acme"].AuthInfo; got != "anna@example.com" {
		t.Errorf("anna's acme now belongs to %s", got)
	}
	// A later admin login returns there.
	if _, cfg, err = login(admin, "", "", platform{}); err != nil || cfg.CurrentContext != "acme@github|1" {
		t.Errorf("admin again: %s, %v", where(cfg), err)
	}

	// An account that has left a tenant loses its context.
	anna.groups, anna.reads = []string{"customer:acme"}, []string{"acme"}
	if _, cfg, err = login(anna, "", "", platform{}); err != nil || where(cfg) != "acme anna@example.com/acme/acme-default" || cfg.Contexts["beta"] != nil {
		t.Errorf("anna after leaving beta: %s, beta %+v, %v", where(cfg), cfg.Contexts["beta"], err)
	}

	// Logout removes the account, its tenants and its tokens.
	path, _ := oidc{issuer: idp.URL, clientID: "abc", session: "bob@example.com"}.cachePath()
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("bob's tokens: %v", err)
	}
	var lo bytes.Buffer
	if err := logout(&lo, access(), "bob@example.com"); err != nil {
		t.Fatal(err)
	}
	cfg, _ = clientcmd.LoadFromFile(kubeconfig)
	if cfg.Contexts["gamma"] != nil || cfg.AuthInfos["bob@example.com"] != nil {
		t.Errorf("bob's entries stay after logout")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("bob's tokens stay after logout: %v", err)
	}
	if got := accounts(cfg); !slices.Equal(got, []string{"anna@example.com", "github|1"}) {
		t.Errorf("accounts after logout = %v", got)
	}

	// --name renames the account, and its tokens stay with the person.
	name = "work"
	out, cfg, err = login(anna, "", "", platform{})
	if err != nil || where(cfg) != "acme work/acme/acme-default" || cfg.AuthInfos["anna@example.com"] != nil || !strings.Contains(out, "Signed in as anna@example.com, account work\n") {
		t.Fatalf("anna --name work: %s, %v\n%s", where(cfg), err, out)
	}
	if got, _ := oidcFrom(cfg.AuthInfos["work"]); got.session != "anna@example.com" {
		t.Errorf("work's session = %q", got.session)
	}
	// A later sign-in keeps the name, --account takes it, and someone else
	// cannot have it.
	if _, cfg, err = login(anna, "", "", platform{}); err != nil || where(cfg) != "acme work/acme/acme-default" {
		t.Errorf("anna again: %s, %v", where(cfg), err)
	}
	if _, _, err = login(anna, "work", "", platform{}); err != nil {
		t.Errorf("login --account work as anna: %v", err)
	}
	if _, cfg, err = login(anna, "anna@example.com", "", platform{}); err != nil || where(cfg) != "acme work/acme/acme-default" {
		t.Errorf("login --account anna@example.com keeps the name work: %s, %v", where(cfg), err)
	}
	name = "a‮b"
	if _, _, err = login(anna, "", "", platform{}); err == nil || !strings.Contains(err.Error(), "invalid account name") {
		t.Errorf("--name with a bidi override: %v", err)
	}
	if _, _, err = login(bob, "work", "", platform{}); err == nil || !strings.Contains(err.Error(), "signed in as bob@example.com, not work") {
		t.Errorf("login --account work as bob: %v", err)
	}
	name = "work"
	if _, _, err = login(bob, "", "", platform{}); err == nil || !strings.Contains(err.Error(), `the account name "work" is anna@example.com's`) {
		t.Errorf("bob --name work: %v", err)
	}

	// An entry without a session, as make login wrote before accounts, is
	// taken over, and the admin's contexts follow the new name.
	cfg.AuthInfos["airo"] = execUser(oidc{issuer: idp.URL, clientID: "abc"}, "")
	if err := clientcmd.WriteToFile(*cfg, kubeconfig); err != nil {
		t.Fatal(err)
	}
	name = "airo"
	if _, cfg, err = login(admin, "", "", platform{}); err != nil || where(cfg) != "acme@airo airo/acme/acme-default" || cfg.Contexts["airo"] == nil || cfg.AuthInfos["github|1"] != nil {
		t.Errorf("admin --name airo: %s, %v", where(cfg), err)
	}
	if got := accounts(cfg); !slices.Equal(got, []string{"airo", "work"}) {
		t.Errorf("accounts after renames = %v", got)
	}
}

// A new browser sign-in as someone else does not replace an account's
// tokens.
func TestTokenRefusesAnotherPerson(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CACHE_HOME", dir)

	o := oidc{issuer: issuer(t, idToken("auth0|3", "bob@example.com")).URL, clientID: "abc", session: "anna@example.com"}
	path, err := o.cachePath()
	if err != nil {
		t.Fatal(err)
	}
	expired := map[string]any{"exp": time.Now().Add(-time.Minute).Unix(), "sub": "auth0|2", "email": "anna@example.com"}
	payload, _ := json.Marshal(expired)
	if err := save(path, tokens{IDToken: "e30." + base64.RawURLEncoding.EncodeToString(payload) + ".sig", RefreshToken: "old-refresh"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := o.token(context.Background(), &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "signed in as bob@example.com, but these tokens are for anna@example.com") {
		t.Errorf("token = %v", err)
	}
	if got := load(path); got.RefreshToken != "old-refresh" {
		t.Errorf("the cache was replaced: %+v", got)
	}
}

// Without cached tokens, a new sign-in must be the account the kubeconfig
// names, and an email with control characters falls back to the user ID.
func TestSameAccountWithoutCache(t *testing.T) {
	o := oidc{session: "anna@example.com"}
	if err := o.sameAccount(idToken("auth0|2", "anna@example.com"), ""); err != nil {
		t.Errorf("anna as anna: %v", err)
	}
	if err := o.sameAccount(idToken("auth0|3", "bob@example.com"), ""); err == nil || !strings.Contains(err.Error(), "signed in as bob@example.com, but these tokens are for anna@example.com") {
		t.Errorf("bob as anna: %v", err)
	}
	if got, err := accountName(idToken("auth0|4", "eve\x1b[2J@example.com")); err != nil || got != "auth0|4" {
		t.Errorf("accountName with a control character = %q, %v; want the user ID", got, err)
	}
}
