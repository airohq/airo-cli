package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestTenantView(t *testing.T) {
	for _, tt := range []struct {
		name        string
		args        []string
		groups      []string
		token       string
		owner       string
		labels      map[string]string
		forbidden   bool
		wantDetails string
		wantErr     string
	}{
		{
			name: "membership regardless of project", args: []string{"tenant", "view", "-n", "unrelated"}, groups: []string{"tenant:acme"}, token: "customer-token", owner: "acme",
			labels: map[string]string{
				"solutions.airohq.dev/adlc":       "true",
				"solutions.airohq.dev/preview":    "true",
				"capabilities.airohq.dev/agents":  "true",
				"capabilities.airohq.dev/preview": "pending",
				"capabilities.airohq.dev/tunnels": "true",
				"features.airohq.dev/legacy":      "true",
				"customer":                        "true",
			},
			wantDetails: "SOLUTION STATE adlc enabled preview enabled CAPABILITY STATE agents enabled preview disabled tunnels enabled",
		},
		{
			name: "explicit tenant", args: []string{"tenants", "view", "--context", "admin", "other"},
			token: "admin-token", owner: "other",
			wantDetails: "No solution labels. No capability labels.",
		},
		{
			name: "capabilities only", args: []string{"tenant", "view", "acme"}, token: "customer-token", owner: "acme",
			labels:      map[string]string{"capabilities.airohq.dev/agents": "true"},
			wantDetails: "No solution labels. CAPABILITY STATE agents enabled",
		},
		{
			name: "no tenant membership", args: []string{"tenant", "view", "--context", "admin"}, token: "admin-token",
			wantErr: "then `airo tenant view NAME`",
		},
		{
			name: "several memberships", args: []string{"tenant", "view", "--context", "multi"}, token: "multi-token",
			groups: []string{"tenant:acme", "tenant:other"}, wantErr: "several tenants (acme, other): name one, as in `airo tenant view NAME`",
		},
		{
			name: "tenant read denied", args: []string{"tenant", "view", "other"}, token: "customer-token", owner: "other",
			forbidden: true, wantErr: "read tenant other: forbidden",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer "+tt.token {
					t.Errorf("unexpected credentials on %s", r.URL.Path)
				}
				w.Header().Set("Content-Type", "application/json")
				switch r.Method + " " + r.URL.Path {
				case "POST /apis/authentication.k8s.io/v1/selfsubjectreviews":
					_ = json.NewEncoder(w).Encode(map[string]any{
						"apiVersion": "authentication.k8s.io/v1", "kind": "SelfSubjectReview",
						"status": map[string]any{"userInfo": map[string]any{"username": "user", "groups": tt.groups}},
					})
				case "GET /apis/capsule.clastix.io/v1beta2/tenants/" + tt.owner:
					if tt.forbidden {
						w.WriteHeader(http.StatusForbidden)
						_, _ = w.Write([]byte(`{"apiVersion":"v1","kind":"Status","status":"Failure","reason":"Forbidden","message":"forbidden","code":403}`))
						return
					}
					meta := map[string]any{"name": tt.owner}
					if tt.labels != nil {
						meta["labels"] = tt.labels
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"apiVersion": "capsule.clastix.io/v1beta2", "kind": "Tenant", "metadata": meta})
				default:
					t.Errorf("unexpected request for %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(server.Close)
			out, err := runIdentityCommand(t, identityConfig(t, server.URL), tt.args...)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) || out != "" {
					t.Fatalf("output %q, error %v, want %q", out, err, tt.wantErr)
				}
				return
			}
			want := "Tenant: " + tt.owner + " " + tt.wantDetails
			if got := strings.Join(strings.Fields(out), " "); err != nil || got != want {
				t.Fatalf("output %q, error %v, want %q", got, err, want)
			}
		})
	}
}

func TestTenantCreate(t *testing.T) {
	const api = "/apis/capsule.clastix.io/v1beta2"
	for _, tt := range []struct {
		name               string
		flags              []string
		wantPost, wantWait bool
		wantErr            string
	}{
		{"defaults", []string{"--wait"}, true, true, ""},
		{"reconcile denied", []string{"--wait"}, true, true, ""},
		{"no wait", nil, true, false, ""},
		{"wrong owner", []string{"--wait"}, true, true, "belongs to tenant other"},
		{"server preview", []string{"--dry-run=server", "--capability", "agents,credentials", "-o", "json", "--wait"}, true, false, ""},
		{"client preview", []string{"--dry-run=client", "-o", "yaml"}, false, false, ""},
		{"customer denied", nil, true, false, "forbidden"},
		{"invalid timeout", []string{"--timeout", "0s"}, false, false, "--timeout"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			discovery := resourceDiscovery()
			var post, project, platform, patched bool
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.Method + " " + r.URL.Path {
				case "GET " + api:
					w.Write([]byte(`{"kind":"APIResourceList","groupVersion":"capsule.clastix.io/v1beta2","resources":[{"name":"tenants","kind":"Tenant","namespaced":false,"verbs":["create"]}]}`))
				case "POST " + api + "/tenants":
					post = true
					if tt.wantErr == "forbidden" {
						w.WriteHeader(http.StatusForbidden)
						w.Write([]byte(`{"apiVersion":"v1","kind":"Status","status":"Failure","reason":"Forbidden","message":"forbidden","code":403}`))
						return
					}
					var obj map[string]any
					if err := json.NewDecoder(r.Body).Decode(&obj); err != nil {
						t.Error(err)
						return
					}
					meta := obj["metadata"].(map[string]any)
					if meta["name"] != "acme" || obj["spec"] != nil || meta["namespace"] != nil {
						t.Errorf("unexpected tenant %v", obj)
					}
					if tt.name == "server preview" {
						labels := meta["labels"].(map[string]any)
						if r.URL.Query().Get("dryRun") != "All" || len(labels) != 2 || labels["capabilities.airohq.dev/agents"] != "true" || labels["capabilities.airohq.dev/credentials"] != "true" {
							t.Errorf("unexpected preview %v %v", r.URL, labels)
						}
					} else if meta["labels"] != nil || r.URL.Query().Has("dryRun") {
						t.Errorf("unexpected defaults %v %v", r.URL, obj)
					}
					json.NewEncoder(w).Encode(obj)
				case "GET /apis/infra.contrib.fluxcd.io/v1alpha2":
					w.Write([]byte(`{"kind":"APIResourceList","groupVersion":"infra.contrib.fluxcd.io/v1alpha2","resources":[{"name":"terraforms","kind":"Terraform","namespaced":true,"verbs":["patch"]}]}`))
				case "PATCH /apis/infra.contrib.fluxcd.io/v1alpha2/namespaces/identity/terraforms/auth0":
					if !post || patched || project || r.Header.Get("Content-Type") != "application/merge-patch+json" {
						t.Error("expected one merge patch after creation and before waiting")
					}
					patched = true
					var patch map[string]map[string]map[string]string
					if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
						t.Error(err)
						return
					}
					annotations := patch["metadata"]["annotations"]
					if _, err := time.Parse(time.RFC3339Nano, annotations["reconcile.fluxcd.io/requestedAt"]); err != nil || len(patch) != 1 || len(patch["metadata"]) != 1 || len(annotations) != 1 {
						t.Errorf("unexpected patch %v", patch)
					}
					if tt.name == "reconcile denied" {
						w.WriteHeader(http.StatusForbidden)
						w.Write([]byte(`{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"Forbidden","message":"forbidden","code":403}`))
						return
					}
					w.Write([]byte(`{"apiVersion":"infra.contrib.fluxcd.io/v1alpha2","kind":"Terraform","metadata":{"name":"auth0","namespace":"identity"}}`))
				case "GET /api/v1/namespaces/acme-default", "GET /api/v1/namespaces/acme-platform":
					owner := "acme"
					if strings.HasSuffix(r.URL.Path, "-platform") {
						platform = true
						owner = "platform"
						if tt.name == "wrong owner" {
							owner = "other"
						}
					} else {
						project = true
					}
					json.NewEncoder(w).Encode(map[string]any{
						"apiVersion": "v1", "kind": "Namespace",
						"metadata": map[string]any{
							"name":   strings.TrimPrefix(r.URL.Path, "/api/v1/namespaces/"),
							"labels": map[string]string{"capsule.clastix.io/tenant": owner},
						},
						"status": map[string]string{"phase": "Active"},
					})
				default:
					discovery.ServeHTTP(w, r)
				}
			}))
			t.Cleanup(server.Close)
			args := append([]string{"tenant", "create", "acme"}, tt.flags...)
			out, stderr, err := runIdentityWithStderr(t, identityConfig(t, server.URL), args...)
			server.Close()
			wantPatch := tt.wantPost && tt.name != "server preview" && tt.name != "customer denied"
			if patched != wantPatch {
				t.Errorf("patched %v, want %v", patched, wantPatch)
			}
			if tt.name == "reconcile denied" {
				if !strings.Contains(stderr, "scheduled") || !strings.Contains(stderr, "forbidden") {
					t.Errorf("missing warning: %q", stderr)
				}
			} else if err == nil && stderr != "" {
				t.Errorf("unexpected stderr: %s", stderr)
			}
			if post != tt.wantPost || project != tt.wantWait || platform != tt.wantWait {
				t.Errorf("post %v project %v platform %v", post, project, platform)
			}
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("got %v, want %s", err, tt.wantErr)
				}
			} else if err != nil || !strings.Contains(out, "acme") {
				t.Fatalf("output %q, err %v", out, err)
			}
		})
	}
}

func TestTenantCreateHidden(t *testing.T) {
	out, err := runIdentityCommand(t, identityConfig(t, "https://example.test"), "tenant", "--help")
	if err != nil || strings.Contains(out, "create") || !strings.Contains(out, "view") {
		t.Fatalf("help %q, err %v", out, err)
	}
}
