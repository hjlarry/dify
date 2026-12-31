package transport_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/commercial/httpclient"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestBuiltinWorkspaceRoles(t *testing.T) {
	f := fixture(t)
	jar := f.setup()
	who := payload(f.expect("GET", "/identity", "", jar, 200))
	tenant, owner := who["tenant"].(string), who["account"].(string)
	const base = "/console/api/workspaces/current/rbac/"
	list := func(query string) commercial.RoleList {
		t.Helper()
		var out commercial.RoleList
		if err := json.Unmarshal(f.expect("GET", base+"roles"+query, "", jar, 200).Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if l := list(""); l.Pagination == nil || l.Pagination.Total != 3 || l.Pagination.Pages != 1 || l.Pagination.Limit != 3 || len(l.Data) != 3 || l.Data[0].Name != "admin" {
		t.Fatal(l)
	}
	f.auth.Config.DatasetOperators = true
	l := list("?page=1&results_per_page=2&include_owner=1&reverse=true")
	if l.Pagination.Pages != 3 || l.Pagination.Total != 5 || len(l.Data) != 2 || l.Data[0].ID != "dataset_operator" || len(l.Data[0].Keys) != 15 {
		t.Fatal(l)
	}
	l = list("?page_number=3&limit=2&include_owner=1&reverse=true")
	if len(l.Data) != 1 || l.Data[0].Tag != "owner" || len(l.Data[0].Keys) != 63 || !l.Data[0].System() {
		t.Fatal(l)
	}
	if l = list("?page=100&limit=99"); len(l.Data) != 0 || l.Data == nil {
		t.Fatal(l)
	}
	f.expect("GET", base+"roles?limit=0", "", jar, 422)
	f.expect("GET", base+"roles?include_owner=2", "", jar, 422)
	path := func(id string) string { return base + "members/" + id + "/rbac-roles" }
	get := func(id string) commercial.BoundRoles {
		t.Helper()
		var out commercial.BoundRoles
		if err := json.Unmarshal(f.expect("GET", path(id), "", jar, 200).Body.Bytes(), &out); err != nil || out.Account != id {
			t.Fatal(err)
		}
		return out
	}
	if roles := get(owner).Roles; len(roles) != 1 || roles[0].Tag != "owner" || roles[0].Tenant == nil || *roles[0].Tenant != tenant || len(roles[0].Keys) != 69 {
		t.Fatal(roles)
	}
	member := uuid.NewString()
	if roles := get(member).Roles; roles == nil || len(roles) != 0 {
		t.Fatal(roles)
	}
	pgtest.Exec(t, f.db, "INSERT INTO accounts(id,name,email,status) VALUES($1,'Operator','op@example.org','active')", member)
	pgtest.Exec(t, f.db, "INSERT INTO tenant_account_joins(tenant_id,account_id,role) VALUES($1,$2,'dataset_operator')", tenant, member)
	if roles := get(member).Roles; len(roles) != 1 || len(roles[0].Keys) != 16 || roles[0].Tag != "dataset_operator" {
		t.Fatal(roles)
	}
	f.expect("PUT", path(member), `{"role_ids":[42]}`, jar, 422)
	for _, ids := range []string{"null", "[]", `["admin","editor"]`, `["bad"]`} {
		if got := payload(f.expect("PUT", path(member), fmt.Sprintf(`{"role_ids":%s}`, ids), jar, 400)); got["code"] != "invalid_param" {
			t.Fatal(got)
		}
	}
	f.expect("PUT", path(member), `{"role_ids":["admin"]}`, jar, 200)
	if roles := get(member).Roles; len(roles) != 1 || roles[0].Tag != "admin" {
		t.Fatal(roles)
	}
	f.expect("PUT", path(member), `{"role_ids":["admin"]}`, jar, 400)
	pgtest.Exec(t, f.db, "UPDATE tenant_account_joins SET role='normal' WHERE tenant_id=$1 AND account_id=$2", tenant, owner)
	f.expect("PUT", path(member), `{"role_ids":["editor"]}`, jar, 403)
}

// spec: workspace-rbac/cloud-sandbox-rejects-rbac-management-mutations-while-allowing-reads
func TestEnterpriseRoleDirectory(t *testing.T) {
	testRoleEditions(t, verifyEnterpriseRoleDirectory)
}

func verifyEnterpriseRoleDirectory(t *testing.T, f *consoleFixture, jar cookies) {
	who := payload(f.expect("GET", "/identity", "", jar, 200))
	tenant, owner := who["tenant"].(string), who["account"].(string)
	role, member, space := uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec := func(q string, args ...any) { t.Helper(); pgtest.Exec(t, f.db, q, args...) }
	exec("INSERT INTO knowledge_fs_control_spaces(id,tenant_id,owner_account_id,provisioning_key) VALUES($1,$2,$3,'space')", space, tenant, owner)
	exec("INSERT INTO knowledge_fs_authorization_revisions(tenant_id,control_space_id) VALUES($1,$2)", tenant, space)
	exec("INSERT INTO accounts(id,email,name,status) VALUES($1,'member@example.org','Member','active')", member)
	exec("INSERT INTO tenant_account_joins(tenant_id,account_id,role) VALUES($1,$2,'normal')", tenant, member)
	var allow, fail atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Inner-Tenant-Id") != tenant {
			t.Error("workspace not bound")
		}
		q := r.URL.Query()
		switch r.URL.Path {
		case "/inner/api/rbac/check-access":
			var req map[string]string
			if json.NewDecoder(r.Body).Decode(&req) != nil || req["scene"] != "workspace_role_manage" && req["scene"] != "workspace_member_manage" {
				t.Error(req)
			}
			_, _ = fmt.Fprintf(w, `{"allowed":%t}`, allow.Load())
		case "/inner/api/rbac/roles/item", "/inner/api/rbac/roles", "/inner/api/rbac/roles/copy":
			if q.Get("language") != "ja" || r.Header.Get("X-Inner-Account-Id") != owner {
				t.Error("role context")
			}
			if fail.Load() {
				http.Error(w, "error", http.StatusServiceUnavailable)
				return
			}
			if r.Method == "DELETE" {
				_, _ = fmt.Fprint(w, `{}`)
				return
			}
			_, _ = fmt.Fprintf(w, `{"id":%q,"tenant_id":%q,"name":"Help","type":"workspace"}`, role, tenant)
		case "/inner/api/rbac/access-policies", "/inner/api/rbac/access-policies/item", "/inner/api/rbac/access-policies/copy":
			if q.Get("language") != "ja" || r.Header.Get("X-Inner-Account-Id") != owner {
				t.Error(q)
			}
			p := fmt.Sprintf(`{"id":%q,"resource_type":"app","tenant_id":%q,"name":"Read","permission_keys":["app_view"]}`, role, tenant)
			if r.Method == "GET" && q.Get("id") == "" {
				if q.Get("resource_type") != "app" || q.Get("page_number") != "2" {
					t.Error(q)
				}
				_, _ = fmt.Fprintf(w, `{"data":[%s]}`, p)
				return
			}
			if r.Method == "PUT" {
				var v commercial.PolicyMutation
				if json.NewDecoder(r.Body).Decode(&v) != nil || v.Kind != "" || v.Name != "Read" || v.Permissions == nil {
					t.Error(v)
				}
			}
			_, _ = fmt.Fprint(w, p)
		case "/inner/api/rbac/roles/members":
			if q.Get("role_id") != role || q.Get("results_per_page") != "5" {
				t.Error(q)
			}
			_, _ = fmt.Fprintf(w, `{"data":[{"account_id":%q,"account_name":"Member"}]}`, member)
		case "/inner/api/rbac/members/rbac-roles":
			if q.Get("account_id") != member {
				t.Error(q)
			}
			_, _ = fmt.Fprintf(w, `{"account_id":%q,"roles":[{"id":%q,"name":"Help","type":"workspace"}]}`, member, role)
		case "/inner/api/rbac/role-permissions/catalog", "/inner/api/rbac/role-permissions/catalog/app", "/inner/api/rbac/role-permissions/catalog/dataset", "/inner/api/rbac/role-permissions/catalog/agent":
			_, _ = fmt.Fprint(w, `{"groups":[]}`)
		default:
			t.Error(r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	_, gateway, err := httpclient.New(config.Config{Edition: "COMMUNITY", RBACEnabled: true, EnterpriseRBACAPIURL: server.URL, EnterpriseAPISecret: "test"})
	if err != nil {
		t.Fatal(err)
	}
	f.auth.Config.RBACEnabled = true
	f.auth.Enterprise = gateway
	const base = "/console/api/workspaces/current/rbac/"
	const lang = "?language=JA"
	item := base + "roles/" + role
	f.expect("POST", base+"roles"+lang, `{"name":"Help"}`, jar, 403)
	policies := base + "access-policies"
	policy := policies + "/" + role
	f.expect("GET", policies+lang, "", jar, 403)
	allow.Store(true)
	f.expect("GET", policies+lang+"&page=2&resource_type=app", "", jar, 200)
	f.expect("POST", policies+lang, `{"name":"x","resource_type":"workspace"}`, jar, 422)
	f.expect("POST", policies+lang, `{"name":"x","resource_type":"app","permission_keys":null}`, jar, 422)
	f.expect("POST", policies+lang, `{"name":"Read","resource_type":"app"}`, jar, 201)
	f.expect("PUT", policy+lang, `{"name":"Read","resource_type":"dataset"}`, jar, 200)
	f.expect("GET", policy+lang, "", jar, 200)
	f.expect("POST", policy+"/copy"+lang, "", jar, 201)
	f.expect("DELETE", policy+lang, "", jar, 200)
	for _, suffix := range []string{"", "/app", "/dataset", "/agent"} {
		f.expect("GET", base+"role-permissions/catalog"+suffix, "", jar, 200)
	}
	f.expect("GET", item+lang, "", jar, 200)
	f.expect("GET", item+"/members?limit=5", "", jar, 200)
	f.expect("POST", base+"roles"+lang, `{"name":"Help","permission_keys":[false]}`, jar, 422)
	f.expect("POST", base+"roles"+lang, `{"name":"Help"}`, jar, 201)
	f.expect("POST", item+"/copy"+lang, `{"copy_member":false}`, jar, 201)
	fail.Store(true)
	f.expect("PUT", item+lang, `{"name":"Failed"}`, jar, 503)
	fail.Store(false)
	f.expect("PUT", item+lang, `{"name":"Help"}`, jar, 200)
	memberPath := base + "members/" + member + "/rbac-roles"
	f.expect("GET", memberPath, "", jar, 200)
	f.expect("PUT", memberPath, fmt.Sprintf(`{"role_ids":[%q]}`, role), jar, 200)
	f.expect("DELETE", item+lang, "", jar, 200)
	var epoch int
	if err = f.db.QueryRow(t.Context(), "SELECT membership_epoch FROM knowledge_fs_authorization_revisions WHERE control_space_id=$1", space).Scan(&epoch); err != nil || epoch != 3 {
		t.Fatal("expected only successful update, binding and deletion to invalidate", epoch, err)
	}
}
