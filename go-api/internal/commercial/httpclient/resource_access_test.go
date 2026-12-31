package httpclient_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/commercial/httpclient"
	"github.com/langgenius/dify/go-api/internal/platform/config"
)

func TestMigrationPolicyBatch(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		if query.Get("dataset_id") != "d" || query.Has("account_id") {
			t.Error(r.URL)
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /inner/api/rbac/datasets/whitelist":
			_, _ = fmt.Fprint(w, `{"account_ids":null,"rbac_whitelist_scope":"only_me","scope":"specific"}`)
		case "PUT /inner/api/rbac/datasets/user-access-policies":
			var body map[string][]string
			if json.NewDecoder(r.Body).Decode(&body) != nil || !slices.Equal(body["access_policy_ids"], []string{"default"}) || !slices.Equal(body["account_ids"], []string{"a", "b"}) {
				t.Error(body)
			}
			_, _ = fmt.Fprint(w, `{"data":[]}`)
		default:
			t.Error(r.Method, r.URL)
		}
	}))
	defer server.Close()
	_, p, err := httpclient.New(config.Config{Edition: "COMMUNITY", RBACEnabled: true, EnterpriseRBACAPIURL: server.URL, EnterpriseAPISecret: "ee"})
	if err != nil {
		t.Fatal(err)
	}
	target := commercial.AccessTarget{Tenant: "t", Actor: "owner", Kind: "dataset", Resource: "d"}
	v, err := p.ResourceWhitelist(t.Context(), target, nil)
	if err != nil || v.LegacyScope != "only_me" {
		t.Fatal(v, err)
	}
	encoded, err := json.Marshal(v)
	if err != nil || string(encoded) != `{"account_ids":[],"automatic_include_workspace_members":false}` {
		t.Fatal(string(encoded), err)
	}
	update := commercial.PolicyUserUpdate{Policies: []string{"default"}}
	if _, err := p.SaveUserPolicies(t.Context(), target, "", update); err == nil {
		t.Fatal("missing target")
	}
	update.Accounts = []string{"a", "b"}
	if _, err := p.SaveUserPolicies(t.Context(), target, "", update); err != nil {
		t.Fatal(err)
	}
}
