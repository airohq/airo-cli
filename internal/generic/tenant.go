package generic

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/cli-runtime/pkg/genericclioptions"
	"k8s.io/client-go/metadata"
	"k8s.io/client-go/rest"
)

// An account may belong to several tenants, and capsule-proxy answers a list
// with the objects of all of them: it cannot know which tenant the person
// chose, because every tenant of the account shares one identity. A list
// in a tenant therefore hides what belongs to another tenant, and keeps
// what belongs to none (DESIGN.md#arguments-and-flags).
const (
	// TenantLabel names the tenant of a tenant-owned cluster-scoped kind,
	// such as a Connection (platform ADR-045).
	TenantLabel = "airohq.dev/tenant"
	// ProjectTenantLabel names the tenant of a project, as Capsule labels
	// each Namespace.
	ProjectTenantLabel = "capsule.clastix.io/tenant"
	// allTenantsFlag lists across every tenant the account may read.
	allTenantsFlag = "all-tenants"
)

var namespaces = schema.GroupVersionResource{Version: "v1", Resource: "namespaces"}

type tenantKey struct{}

// WithTenant records the tenant a command works in, which lists keep to.
func WithTenant(ctx context.Context, tenant string) context.Context {
	return context.WithValue(ctx, tenantKey{}, tenant)
}

// TenantOf is the tenant WithTenant recorded, or "" without one.
func TenantOf(ctx context.Context) string {
	tenant, _ := ctx.Value(tenantKey{}).(string)
	return tenant
}

// tenantScope decides which listed objects to show, and adds the Tenant
// column when a list spans tenants.
type tenantScope struct {
	// tenant keeps the list to one tenant; "" keeps every object.
	tenant string
	// column adds a Tenant column to tables.
	column bool
	// projects reads which tenant each visible project belongs to.
	projects func() (map[string]string, error)

	once   sync.Once
	byName map[string]string
	err    error
}

// newTenantScope returns the scope of a list, or nil when it needs none: an
// account without a tenant, such as a platform admin's, lists as kubectl.
func newTenantScope(ctx context.Context, cfg *rest.Config, allTenants bool) *tenantScope {
	tenant := TenantOf(ctx)
	if tenant == "" {
		return nil
	}
	s := &tenantScope{tenant: tenant, column: allTenants}
	if allTenants {
		s.tenant = ""
	}
	s.projects = func() (map[string]string, error) {
		c, err := metadata.NewForConfig(cfg)
		if err != nil {
			return nil, err
		}
		// Keeping to one tenant needs only its projects; the Tenant column
		// needs every one the account may read.
		opts := metav1.ListOptions{}
		if s.tenant != "" {
			opts.LabelSelector = ProjectTenantLabel + "=" + s.tenant
		}
		list, err := c.Resource(namespaces).List(ctx, opts)
		if err != nil {
			return nil, fmt.Errorf("read the tenants of your projects: %w", err)
		}
		byName := make(map[string]string, len(list.Items))
		for _, ns := range list.Items {
			byName[ns.Name] = ns.Labels[ProjectTenantLabel]
		}
		return byName, nil
	}
	return s
}

// objectMeta is what a listed object, or a table row's object, tells of
// its tenant.
type objectMeta struct {
	Metadata struct {
		Namespace string            `json:"namespace"`
		Labels    map[string]string `json:"labels"`
	} `json:"metadata"`
}

// tenantOf is the tenant an object belongs to: its project's for a
// namespaced object, its label's otherwise, and "" for none.
func (s *tenantScope) tenantOf(raw []byte) (tenant string, known bool, err error) {
	var m objectMeta
	if len(raw) == 0 || json.Unmarshal(raw, &m) != nil {
		return "", false, nil
	}
	if ns := m.Metadata.Namespace; ns != "" {
		s.once.Do(func() { s.byName, s.err = s.projects() })
		if s.err != nil {
			return "", false, s.err
		}
		return s.byName[ns], true, nil
	}
	if t := m.Metadata.Labels[TenantLabel]; t != "" {
		return t, true, nil
	}
	return m.Metadata.Labels[ProjectTenantLabel], true, nil
}

// keep reports whether an object of the tenant belongs in the list. A
// namespaced object outside the tenant's projects never does.
func (s *tenantScope) keep(tenant string, namespaced bool) bool {
	if s.tenant == "" {
		return true
	}
	return tenant == s.tenant || (tenant == "" && !namespaced)
}

// filter rewrites a list response, a Table or any kind of List, and leaves
// every other response as it came.
func (s *tenantScope) filter(body []byte) ([]byte, error) {
	var head struct {
		Kind  string          `json:"kind"`
		Items json.RawMessage `json:"items"`
	}
	if json.Unmarshal(body, &head) != nil {
		return body, nil
	}
	switch {
	case head.Kind == "Table":
		return s.filterTable(body)
	case strings.HasSuffix(head.Kind, "List") && head.Items != nil:
		return s.filterList(body)
	}
	return body, nil
}

func (s *tenantScope) filterTable(body []byte) ([]byte, error) {
	var table metav1.Table
	if err := json.Unmarshal(body, &table); err != nil {
		return body, nil
	}
	if s.column {
		table.ColumnDefinitions = append(table.ColumnDefinitions, metav1.TableColumnDefinition{
			Name: "Tenant", Type: "string", Description: "The tenant the object belongs to.",
		})
	}
	rows := table.Rows[:0]
	for _, row := range table.Rows {
		tenant, known, err := s.tenantOf(row.Object.Raw)
		if err != nil {
			return nil, err
		}
		// A row without its object cannot show its tenant: a list that
		// keeps to one tenant leaves it out.
		if (!known && s.tenant != "") || (known && !s.keep(tenant, isNamespaced(row.Object.Raw))) {
			continue
		}
		if s.column {
			row.Cells = append(row.Cells, tenant)
		}
		rows = append(rows, row)
	}
	table.Rows = rows
	return json.Marshal(table)
}

func (s *tenantScope) filterList(body []byte) ([]byte, error) {
	var list map[string]json.RawMessage
	var items []json.RawMessage
	if json.Unmarshal(body, &list) != nil || json.Unmarshal(list["items"], &items) != nil {
		return body, nil
	}
	kept := items[:0]
	for _, item := range items {
		tenant, known, err := s.tenantOf(item)
		if err != nil {
			return nil, err
		}
		if (!known && s.tenant == "") || (known && s.keep(tenant, isNamespaced(item))) {
			kept = append(kept, item)
		}
	}
	raw, err := json.Marshal(kept)
	if err != nil {
		return nil, err
	}
	list["items"] = raw
	return json.Marshal(list)
}

func isNamespaced(raw []byte) bool {
	var m objectMeta
	return json.Unmarshal(raw, &m) == nil && m.Metadata.Namespace != ""
}

// transport filters the list responses that pass it. A watch streams, and
// passes as it came: airo's lists do not watch.
func (s *tenantScope) transport(next http.RoundTripper) http.RoundTripper {
	return roundTripper(func(req *http.Request) (*http.Response, error) {
		read := req.Method == http.MethodGet && req.URL.Query().Get("watch") != "true"
		if read {
			req = acceptJSON(req)
		}
		resp, err := next.RoundTrip(req)
		if err != nil || !read || resp.StatusCode != http.StatusOK ||
			!strings.Contains(resp.Header.Get("Content-Type"), "json") {
			return resp, err
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			return nil, err
		}
		if body, err = s.filter(body); err != nil {
			return nil, err
		}
		resp.Body = io.NopCloser(bytes.NewReader(body))
		resp.ContentLength = int64(len(body))
		resp.Header.Del("Content-Length")
		return resp, nil
	})
}

// acceptJSON drops protobuf from what a read accepts, as the metadata
// client used for completion prefers it: the filter reads JSON.
func acceptJSON(req *http.Request) *http.Request {
	accept := req.Header.Get("Accept")
	if !strings.Contains(accept, "protobuf") {
		return req
	}
	var kept []string
	for _, t := range strings.Split(accept, ",") {
		if !strings.Contains(t, "protobuf") {
			kept = append(kept, t)
		}
	}
	if len(kept) == 0 {
		return req
	}
	req = req.Clone(req.Context())
	req.Header.Set("Accept", strings.Join(kept, ","))
	return req
}

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

// scopeToTenant makes the lists that flags' clients read keep to the
// command's tenant until the returned function restores them.
func scopeToTenant(ctx context.Context, flags *genericclioptions.ConfigFlags, allTenants bool) (func(), error) {
	base, err := flags.ToRESTConfig()
	if err != nil {
		return nil, err
	}
	s := newTenantScope(ctx, rest.CopyConfig(base), allTenants)
	if s == nil {
		return func() {}, nil
	}
	wrap := flags.WrapConfigFn
	flags.WrapConfigFn = func(c *rest.Config) *rest.Config {
		if wrap != nil {
			c = wrap(c)
		}
		c.Wrap(s.transport)
		return c
	}
	return func() { flags.WrapConfigFn = wrap }, nil
}

// projectHeader names kubectl's NAMESPACE column PROJECT, the word people
// see (DESIGN.md#arguments-and-flags). Both are nine columns wide with
// padding, so the table keeps its alignment.
type projectHeader struct {
	w    io.Writer
	done bool
}

func (p *projectHeader) Write(b []byte) (int, error) {
	// kubectl flushes its table writer before the first row, which may
	// write nothing.
	if !p.done && len(b) > 0 {
		p.done = true
		if rest, ok := bytes.CutPrefix(b, []byte("NAMESPACE")); ok {
			if _, err := p.w.Write(append([]byte("PROJECT  "), rest...)); err != nil {
				return 0, err
			}
			return len(b), nil
		}
	}
	return p.w.Write(b)
}
