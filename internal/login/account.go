// An account is one person at one platform: a user entry in the kubeconfig,
// named after the person, and its tokens in airo's cache. Each of the
// account's tenants is a context of that user, and an account without a
// tenant, such as a platform admin's, has a context of its own name.
package login

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode"

	"k8s.io/apimachinery/pkg/runtime"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

// lastContextExtension on a user entry names the context the account was
// last in, so switching to the account returns there.
const lastContextExtension = "airohq.dev/last-context"

// accountName reads who signed in from an ID token: the email address, or
// the issuer's user ID when the token carries none.
func accountName(idToken string) (string, error) {
	c, err := readClaims(idToken)
	switch {
	case err != nil:
		return "", err
	case printable(c.Email):
		return c.Email, nil
	case printable(c.Sub):
		return c.Sub, nil
	}
	return "", errors.New("the ID token names no email or user that can be shown")
}

// printable reports whether a name from the issuer is safe to print in a
// terminal: not empty, and without control characters.
func printable(name string) bool {
	return name != "" && !strings.ContainsFunc(name, unicode.IsControl)
}

// idClaims are the ID token's claims that say who signed in. sub is the
// issuer's user ID, which never changes.
type idClaims struct {
	Email string `json:"email"`
	Sub   string `json:"sub"`
}

func readClaims(idToken string) (idClaims, error) {
	var c idClaims
	parts := strings.Split(idToken, ".")
	if len(parts) != 3 {
		return c, errors.New("the ID token is not a JWT")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return c, fmt.Errorf("read the ID token: %w", err)
	}
	if err := json.Unmarshal(payload, &c); err != nil {
		return c, fmt.Errorf("read the ID token: %w", err)
	}
	return c, nil
}

// accounts returns the kubeconfig's users that sign in through the
// platform and have a context, sorted.
func accounts(cfg *clientcmdapi.Config) []string {
	var names []string
	for _, c := range cfg.Contexts {
		if _, err := oidcFrom(cfg.AuthInfos[c.AuthInfo]); err == nil && !slices.Contains(names, c.AuthInfo) {
			names = append(names, c.AuthInfo)
		}
	}
	slices.Sort(names)
	return names
}

// contextsOf returns the names of the account's contexts, sorted.
func contextsOf(cfg *clientcmdapi.Config, account string) []string {
	var names []string
	for _, name := range slices.Sorted(maps.Keys(cfg.Contexts)) {
		if cfg.Contexts[name].AuthInfo == account {
			names = append(names, name)
		}
	}
	return names
}

// accountContext returns the context to use for the account: the one it was
// last in, else its context without a tenant, else its first.
func accountContext(cfg *clientcmdapi.Config, account string) (string, error) {
	names := contextsOf(cfg, account)
	if _, err := oidcFrom(cfg.AuthInfos[account]); err != nil || len(names) == 0 {
		if all := accounts(cfg); len(all) > 0 {
			return "", fmt.Errorf("no account %q: your accounts are %s", account, strings.Join(all, ", "))
		}
		return "", fmt.Errorf("no account %q: sign in with `airo login`", account)
	}
	if last := lastContext(cfg.AuthInfos[account]); slices.Contains(names, last) {
		return last, nil
	}
	for _, name := range names {
		if cfg.Contexts[name].Extensions[tenantExtension] == nil {
			return name, nil
		}
	}
	return names[0], nil
}

func lastContext(user *clientcmdapi.AuthInfo) string {
	raw, ok := user.Extensions[lastContextExtension].(*runtime.Unknown)
	var name string
	if !ok || json.Unmarshal(raw.Raw, &name) != nil {
		return ""
	}
	return name
}

// makeCurrent makes the context current and remembers it as its account's
// last one.
func makeCurrent(cfg *clientcmdapi.Config, name string) {
	cfg.CurrentContext = name
	user := cfg.AuthInfos[cfg.Contexts[name].AuthInfo]
	if user == nil {
		return
	}
	if user.Extensions == nil {
		user.Extensions = make(map[string]runtime.Object)
	}
	data, _ := json.Marshal(name)
	user.Extensions[lastContextExtension] = &runtime.Unknown{Raw: data}
}

// newContextName names a new context of the account: the tenant's name, or
// the account's for a context without a tenant. When another account holds
// that name, the account's name is added, as in acme@erno@example.com.
func newContextName(cfg *clientcmdapi.Config, account, tenant string) string {
	name := tenant
	if name == "" {
		name = account
	} else if cfg.Contexts[name] != nil {
		name = tenant + "@" + account
	}
	return name
}

// noTenantContext returns the account's context without a tenant, made
// from source when the account has none.
func noTenantContext(cfg *clientcmdapi.Config, source *clientcmdapi.Context) (string, error) {
	for _, name := range contextsOf(cfg, source.AuthInfo) {
		if c := cfg.Contexts[name]; c.Cluster == source.Cluster && c.Extensions[tenantExtension] == nil {
			return name, nil
		}
	}
	name := newContextName(cfg, source.AuthInfo, "")
	if cfg.Contexts[name] != nil {
		return "", fmt.Errorf("the kubeconfig already has a context named %q that is not this account's", name)
	}
	c := source.DeepCopy()
	delete(c.Extensions, tenantExtension)
	c.Namespace = ""
	cfg.Contexts[name] = c
	return name, nil
}

// accountFor names the account of whoever signed in, o with its session set
// to who that is. The name is the one passed, else the name the person's
// account already has, else who signed in. It also
// returns the person's accounts under other names, which take the name.
func accountFor(cfg *clientcmdapi.Config, o oidc, name, expected string) (string, []string, error) {
	var owned []string
	for _, n := range slices.Sorted(maps.Keys(cfg.AuthInfos)) {
		if theirs, err := oidcFrom(cfg.AuthInfos[n]); err == nil && theirs == o {
			owned = append(owned, n)
		}
	}
	if expected != "" && expected != o.session && !slices.Contains(owned, expected) {
		return "", nil, fmt.Errorf("signed in as %s, not %s: sign in as %s, for example in a private browser window", o.session, expected, expected)
	}
	switch {
	case name != "":
		if !printable(name) || strings.ContainsFunc(name, func(r rune) bool { return unicode.IsSpace(r) || unicode.Is(unicode.Cf, r) }) {
			return "", nil, fmt.Errorf("invalid account name %q: use a name without spaces", name)
		}
	case slices.Contains(owned, expected):
		name = expected
	case slices.Contains(owned, o.session):
		name = o.session
	case len(owned) > 0:
		name = owned[0]
	default:
		name = o.session
	}
	if old := cfg.AuthInfos[name]; old != nil && !slices.Contains(owned, name) {
		theirs, err := oidcFrom(old)
		switch {
		case err != nil:
			return "", nil, fmt.Errorf("the kubeconfig already has a user named %q that does not sign in through the platform: rename or remove it, then sign in again", name)
		case theirs.session != "":
			return "", nil, fmt.Errorf("the account name %q is %s's: choose another with `--name`", name, theirs.session)
		}
		// An entry without a session is from before accounts, as make
		// login wrote them: the sign-in takes it over.
	}
	return name, slices.DeleteFunc(owned, func(n string) bool { return n == name }), nil
}

// renameAccount gives the account from's contexts to the account to, and
// renames the contexts named after from. The caller writes to's entry.
func renameAccount(cfg *clientcmdapi.Config, from, to string) {
	renamed := map[string]string{}
	for _, name := range contextsOf(cfg, from) {
		c := cfg.Contexts[name]
		c.AuthInfo = to
		next := name
		if name == from {
			next = to
		} else if tenant, ok := strings.CutSuffix(name, "@"+from); ok {
			next = tenant + "@" + to
		}
		if next != name && cfg.Contexts[next] == nil {
			delete(cfg.Contexts, name)
			cfg.Contexts[next] = c
			renamed[name] = next
		}
	}
	if next, ok := renamed[cfg.CurrentContext]; ok {
		cfg.CurrentContext = next
	}
	old := cfg.AuthInfos[from]
	delete(cfg.AuthInfos, from)
	// to's entry stays, unless it is one from before accounts.
	if o, err := oidcFrom(cfg.AuthInfos[to]); (err == nil && o.session != "") || old == nil {
		return
	}
	user := old.DeepCopy()
	if next, ok := renamed[lastContext(user)]; ok {
		data, _ := json.Marshal(next)
		user.Extensions[lastContextExtension] = &runtime.Unknown{Raw: data}
	}
	cfg.AuthInfos[to] = user
}

// otherAccountWith returns another account that has a context for tenant.
func otherAccountWith(cfg *clientcmdapi.Config, account, tenant string) string {
	for _, name := range slices.Sorted(maps.Keys(cfg.Contexts)) {
		c := cfg.Contexts[name]
		if saved, err := storedTenant(c); err == nil && saved == tenant && c.AuthInfo != account {
			if _, err := oidcFrom(cfg.AuthInfos[c.AuthInfo]); err == nil {
				return c.AuthInfo
			}
		}
	}
	return ""
}
