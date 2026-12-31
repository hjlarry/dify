package httpclient_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/commercial/httpclient"
	"github.com/langgenius/dify/go-api/internal/platform/config"
)

func TestRoleDirectory(t *testing.T) {
	const base = "/inner/api/rbac/"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Header.Get("X-Inner-Tenant-Id") != "w" || r.Header.Get("Enterprise-Api-Secret-Key") != "ee" || q.Get("language") != "zh" {
			t.Error("bad scope")
		}
		if r.URL.Path != base+"roles/members" && r.Header.Get("X-Inner-Account-Id") != "a" {
			t.Error("missing actor")
		}
		role := `{"id":"r","tenant_id":"w","type":"workspace","name":"Support","permission_keys":["skill.view"]}`
		switch r.Method + " " + r.URL.Path {
		case "GET " + base + "role-permissions/catalog", "GET " + base + "role-permissions/catalog/app":
			if q.Has("billing_enabled") != (r.URL.Path == base+"role-permissions/catalog") {
				t.Error(q)
			}
			_, _ = fmt.Fprint(w, `{"groups":[{"group_key":"a","group_name":"App","permissions":[{"key":"k","name":"Read"}]}]}`)
		case "GET " + base + "roles/item":
			if q.Get("billing_enabled") != "true" {
				t.Error(q)
			}
			_, _ = fmt.Fprint(w, role)
		case "POST " + base + "roles", "PUT " + base + "roles/item":
			var payload commercial.RoleMutation
			if json.NewDecoder(r.Body).Decode(&payload) != nil || payload.Name != "Example" || payload.Type != "workspace" || payload.Keys == nil || q.Has("id") != (r.Method == "PUT") {
				t.Error(q, payload)
			}
			_, _ = fmt.Fprint(w, role)
		case "POST " + base + "roles/copy":
			var payload map[string]bool
			if json.NewDecoder(r.Body).Decode(&payload) != nil || !payload["copy_member"] || q.Get("id") != "source" {
				t.Error(q, payload)
			}
			_, _ = fmt.Fprint(w, role)
		case "GET " + base + "roles/members":
			if q.Get("page_number") != "2" || q.Get("role_id") == "" || q.Get("results_per_page") != "3" {
				t.Error(q)
			}
			_, _ = fmt.Fprint(w, `{"role_id":"r","data":[{"account_id":"member","account_name":"Alice","email":"private"}],"pagination":{"current_page":2}}`)
		case "DELETE " + base + "roles/item":
			if q.Get("id") != "r" {
				t.Error(q)
			}
			_, _ = fmt.Fprint(w, `{"message":"success"}`)
		default:
			t.Error(r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	_, p, err := httpclient.New(config.Config{Edition: "COMMUNITY", RBACEnabled: true, EnterpriseAPIURL: srv.URL, EnterpriseAPISecret: "ee"})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	for _, kind := range []string{"", "app"} {
		result, err := p.PermissionCatalog(ctx, "w", "a", kind, "zh", true)
		if err != nil || len(result.Groups) != 1 || len(result.Groups[0].Permissions) != 1 {
			t.Fatal(result, err)
		}
	}
	if _, err = p.PermissionCatalog(ctx, "w", "a", "bad", "zh", false); err == nil {
		t.Fatal("unsupported resource")
	}
	if got, err := p.WorkspaceRole(ctx, "w", "a", "r", "zh", true); err != nil || got.Name != "Support" {
		t.Fatal(got, err)
	}
	if _, err = p.WorkspaceRole(ctx, "w", "a", "other", "zh", true); err == nil {
		t.Fatal("role ID mismatch")
	}
	for _, id := range []string{"", "r"} {
		if _, err = p.SaveRole(ctx, "w", "a", id, "zh", commercial.RoleMutation{Name: "Example"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = p.CopyRole(ctx, "w", "a", "source", "zh", true); err != nil {
		t.Fatal(err)
	}
	query := commercial.RoleQuery{Page: 2, Limit: 3, Language: "zh"}
	if result, err := p.RoleMembers(ctx, "w", "r", query); err != nil || len(result.Data) != 1 || result.Data[0].ID != "member" || result.Pagination.Page != 2 {
		t.Fatal(result, err)
	}
	if _, err = p.RoleMembers(ctx, "w", "wrong", query); err == nil {
		t.Fatal("role member scope")
	}
	if err = p.DeleteRole(ctx, "w", "a", "r", "zh"); err != nil {
		t.Fatal(err)
	}
}
