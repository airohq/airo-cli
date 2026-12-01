package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/clientcmd"
)

// The account belongs to tenants acme and beta, and the API answers for
// both, as capsule-proxy does. A list keeps to the selected tenant unless
// --all-tenants says otherwise.
func TestListsKeepToTheTenant(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	const owner = "capsule.clastix.io/tenant"
	projects := map[string]string{"acme-web": "acme", "beta-api": "beta"}
	// acme-platform is not a project the account can see.
	agents := []map[string]any{
		{"namespace": "acme-web", "name": "web-agent"},
		{"namespace": "beta-api", "name": "api-agent"},
		{"namespace": "acme-platform", "name": "hidden-agent"},
	}
	links := []map[string]any{
		{"name": "acme-slack", "labels": map[string]string{"airohq.dev/tenant": "acme"}},
		{"name": "beta-slack", "labels": map[string]string{"airohq.dev/tenant": "beta"}},
		{"name": "shared"},
	}
	discovery := resourceDiscovery()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if _, pattern := discovery.Handler(r); pattern != "" {
			discovery.ServeHTTP(w, r)
			return
		}
		var items []map[string]any
		kind := "Agent"
		switch r.URL.Path {
		case "/apis/capsule.clastix.io/v1beta2/tenants/beta":
			_, _ = w.Write([]byte(`{"apiVersion":"capsule.clastix.io/v1beta2","kind":"Tenant","metadata":{"name":"beta"}}`))
			return
		case "/api/v1/namespaces":
			tenant, filtered := strings.CutPrefix(r.URL.Query().Get("labelSelector"), owner+"=")
			for name, tname := range projects {
				if !filtered || tname == tenant {
					items = append(items, map[string]any{"name": name, "labels": map[string]string{owner: tname}})
				}
			}
			kind = "Namespace"
		case testResourceAPI + "/agents":
			items = agents
		case testResourceAPI + "/links":
			items, kind = links, "Link"
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		writeList(w, r, kind, items)
	}))
	defer server.Close()
	config := identityConfig(t, server.URL)
	cfg, err := clientcmd.LoadFromFile(config)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Contexts["customer"].Extensions = map[string]runtime.Object{"airohq.dev/tenant": &runtime.Unknown{Raw: []byte(`"acme"`)}}
	if err := clientcmd.WriteToFile(*cfg, config); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		command    string
		want, omit []string
	}{
		{"agent list -A -o name", []string{"web-agent"}, []string{"api-agent", "hidden-agent"}},
		{"agent list --all-namespaces -o name", []string{"web-agent"}, []string{"api-agent"}},
		{"agent list -A", []string{"PROJECT ", "acme-web", "web-agent"}, []string{"NAMESPACE", "beta-api", "TENANT"}},
		{"agent list -A -T", []string{"PROJECT ", "TENANT", "acme-web", "beta-api", "api-agent", "beta"}, nil},
		{"links list -o name", []string{"acme-slack", "shared"}, []string{"beta-slack"}},
		{"links list", []string{"NAME", "acme-slack"}, []string{"beta-slack", "TENANT"}},
		{"links list --all-tenants", []string{"TENANT", "acme-slack", "beta-slack", "beta"}, nil},
		{"links list --tenant beta --project beta-api -o name", []string{"beta-slack", "shared"}, []string{"acme-slack"}},
		// Tab offers the names the list shows.
		{"__completeNoDesc links get ", []string{"acme-slack\n", "shared\n"}, []string{"beta-slack"}},
		{"__completeNoDesc --tenant beta links get ", []string{"beta-slack\n", "shared\n"}, []string{"acme-slack"}},
	} {
		t.Run(tt.command, func(t *testing.T) {
			var out bytes.Buffer
			root := newRoot()
			root.SetOut(&out)
			root.SetErr(&out)
			args := append([]string{"--kubeconfig", config}, strings.Fields(tt.command)...)
			if strings.HasSuffix(tt.command, " ") {
				// The word being completed.
				args = append(args, "")
			}
			root.SetArgs(args)
			if err := root.Execute(); err != nil {
				t.Fatalf("%v: %s", err, &out)
			}
			for _, want := range tt.want {
				if !strings.Contains(out.String(), want) {
					t.Errorf("missing %q in:\n%s", want, &out)
				}
			}
			for _, omit := range tt.omit {
				if strings.Contains(out.String(), omit) {
					t.Errorf("unexpected %q in:\n%s", omit, &out)
				}
			}
		})
	}
}

// writeList answers a list as a Table when kubectl asks for one, with each
// row's object metadata, as the API server does.
func writeList(w http.ResponseWriter, r *http.Request, kind string, items []map[string]any) {
	objects := make([]map[string]any, len(items))
	for i, meta := range items {
		objects[i] = map[string]any{"apiVersion": "example.test/v1", "kind": kind, "metadata": meta}
	}
	if !strings.Contains(r.Header.Get("Accept"), "as=Table") {
		_ = json.NewEncoder(w).Encode(map[string]any{"apiVersion": "v1", "kind": kind + "List", "items": objects})
		return
	}
	rows := make([]map[string]any, len(objects))
	for i, obj := range objects {
		rows[i] = map[string]any{"cells": []any{obj["metadata"].(map[string]any)["name"]}, "object": obj}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"apiVersion": "meta.k8s.io/v1", "kind": "Table",
		"columnDefinitions": []map[string]any{{"name": "Name", "type": "string"}},
		"rows":              rows,
	})
}
