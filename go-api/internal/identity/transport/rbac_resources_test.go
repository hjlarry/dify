package transport_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/commercial/httpclient"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func withResourceRBAC(t *testing.T, f *consoleFixture, tenant, actor string, h http.HandlerFunc) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Inner-Tenant-Id") != tenant || r.Header.Get("X-Inner-Account-Id") != actor {
			t.Error("missing actor or tenant")
		}
		h(w, r)
	}))
	t.Cleanup(server.Close)
	_, ee, err := httpclient.New(config.Config{Edition: "COMMUNITY", RBACEnabled: true, EnterpriseRBACAPIURL: server.URL, EnterpriseAPISecret: "local"})
	if err != nil {
		t.Fatal(err)
	}
	f.auth.Config.RBACEnabled = true
	f.auth.Enterprise = ee
}

const accessBase = "/console/api/workspaces/current/rbac/"

// spec: workspace-rbac/cloud-sandbox-rejects-rbac-management-mutations-while-allowing-reads
func TestResourceAccess(t *testing.T) {
	testRoleEditions(t, verifyResourceAccess)
}

func verifyResourceAccess(t *testing.T, f *consoleFixture, jar cookies) {
	who := payload(f.expect("GET", "/identity", "", jar, 200))
	tenant, owner := who["tenant"].(string), who["account"].(string)
	member, outside, policy, resource, binding := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, f.db, "INSERT INTO accounts(id,email,name,status,avatar) VALUES($1,'member@example.org','Member','active','logo'),($2,'other@example.org','Private','active','hidden')", member, outside)
	pgtest.Exec(t, f.db, "INSERT INTO tenant_account_joins(tenant_id,account_id,role) VALUES($1,$2,'normal')", tenant, member)
	withResourceRBAC(t, f, tenant, owner, func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/inner/api/rbac/")
		switch path {
		case "check-access":
			_, _ = fmt.Fprint(w, `{"allowed":true}`)
			return
		case "access-policy-bindings/lock", "access-policy-bindings/unlock":
			var v commercial.BindingState
			if json.NewDecoder(r.Body).Decode(&v) != nil || v.ID != binding {
				t.Error(v)
			}
			_, _ = fmt.Fprintf(w, `{"binding_id":%q,"is_locked":%t}`, binding, strings.HasSuffix(path, "/lock"))
			return
		}
		scope := strings.HasPrefix(path, "workspace/")
		prefix, route, _ := strings.Cut(strings.TrimPrefix(path, "workspace/"), "/")
		kind := strings.TrimSuffix(prefix, "s")
		q := r.URL.Query()
		id := ""
		if !scope {
			id = resource
		}
		if q.Get(kind+"_id") != id {
			t.Error(path, q)
		}
		p := fmt.Sprintf(`{"id":%q,"name":"Manage","resource_type":%q}`, policy, kind)
		switch route {
		case "access-policy":
			if scope && q.Get("results_per_page") != "7" {
				t.Error(q)
			}
			_, _ = fmt.Fprintf(w, `{"resource_id":%q,"items":[{"policy":%s,"accounts":[{"account_id":%q},{"account_id":%q},{"account_id":%q,"account_name":"Alias"}]}]}`, id, p, member, outside, member)
		case "access-policy/bindings":
			var v commercial.BindingReplacement
			if !scope || q.Get("policy_id") != policy || json.NewDecoder(r.Body).Decode(&v) != nil || len(v.Accounts) != 1 || v.Accounts[0] != member || v.Roles == nil {
				t.Error(q, v)
			}
			_, _ = fmt.Fprintf(w, `{"policy":%s}`, p)
		case "access-policy/role-bindings", "access-policy/member-bindings":
			if q.Get("policy_id") != policy && (scope || q.Get("policy_id") != "all") {
				t.Error(q)
			}
			_, _ = fmt.Fprint(w, `{"data":[]}`)
		default:
			t.Error(path)
			http.NotFound(w, r)
		}
	})
	for _, kind := range []string{"app", "dataset", "agent"} {
		workspace := accessBase + "workspace/" + kind + "s"
		instance := accessBase + kind + "s/" + resource
		for _, root := range []string{workspace, instance} {
			out := payload(f.expect("GET", root+"/access-policy?limit=7", "", jar, 200))
			_, paginated := out["pagination"]
			if paginated != (root == workspace) || root == instance && out[kind+"_id"] != resource {
				t.Fatal(out)
			}
			accounts := out["items"].([]any)[0].(map[string]any)["accounts"].([]any)
			first := accounts[0].(map[string]any)
			if first["avatar"] != "logo" || first["account_name"] != "Member" || first["email"] != "member@example.org" || accounts[1].(map[string]any)["email"] != "" || accounts[2].(map[string]any)["account_name"] != "Alias" {
				t.Fatal(accounts)
			}
			for _, suffix := range []string{"member-bindings", "role-bindings"} {
				f.expect("GET", root+"/access-policies/"+policy+"/"+suffix, "", jar, 200)
			}
		}
		item := workspace + "/access-policies/" + policy + "/bindings"
		f.expect("PUT", item, `{"role_ids":1}`, jar, 422)
		f.expect("PUT", item, fmt.Sprintf(`{"account_ids":[%q],"role_ids":null}`, member), jar, 200)
		f.expect("GET", workspace+"/access-policies/all/member-bindings", "", jar, 404)
		f.expect("GET", instance+"/access-policies/all/member-bindings", "", jar, 200)
		f.expect("DELETE", instance+"/access-policies/all/member-bindings", fmt.Sprintf(`{"account_ids":[%q]}`, member), jar, 200)
	}
	for _, action := range []string{"lock", "unlock"} {
		f.expect("PUT", accessBase+"access-policy-bindings/"+binding+"/"+action, "", jar, 200)
	}
}

// spec: workspace-rbac/cloud-sandbox-rejects-rbac-management-mutations-while-allowing-reads
func TestResourcePolicyUsers(t *testing.T) {
	testRoleEditions(t, verifyResourcePolicyUsers)
}

func verifyResourcePolicyUsers(t *testing.T, f *consoleFixture, jar cookies) {
	who := payload(f.expect("GET", "/identity", "", jar, 200))
	tenant, owner := who["tenant"].(string), who["account"].(string)
	member, resource := uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, f.db, "INSERT INTO accounts(id,email,name,status) VALUES($1,'user@example.org','User','active')", member)
	pgtest.Exec(t, f.db, "INSERT INTO tenant_account_joins(tenant_id,account_id,role) VALUES($1,$2,'editor')", tenant, member)
	pgtest.Exec(t, f.db, "INSERT INTO apps(id,tenant_id,name,mode,enable_site,enable_api,maintainer) VALUES($1,$2,'App','chat',true,true,$3)", resource, tenant, member)
	pgtest.Exec(t, f.db, "INSERT INTO datasets(id,tenant_id,name,created_by,maintainer) VALUES($1,$2,'Dataset',$3,$3)", resource, tenant, member)
	withResourceRBAC(t, f, tenant, owner, func(w http.ResponseWriter, r *http.Request) {
		kind, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/inner/api/rbac/"), "s/")
		q := r.URL.Query()
		if q.Get(kind+"_id") != resource {
			t.Error(q)
		}
		if r.Method == "GET" {
			if q.Get("page_number") != "2" || q.Get("results_per_page") != "3" {
				t.Error(q)
			}
			_, _ = fmt.Fprintf(w, `{"data":[{"account":{"account_id":%q}},{"account":{"account_id":%q}}],"pagination":{"total_count":7}}`, owner, member)
			return
		}
		var data map[string][]string
		if q.Get("account_id") != member || json.NewDecoder(r.Body).Decode(&data) != nil || data["access_policy_ids"] == nil || (data["account_ids"] == nil) != (kind == "dataset") {
			t.Error(q, data)
		}
		_, _ = fmt.Fprint(w, `{}`)
	})
	for _, kind := range []string{"app", "dataset", "agent"} {
		base := accessBase + kind + "s/" + resource
		res := f.expect("GET", base+"/user-access-policies?page_number=2&limit=3", "", jar, 200)
		var users commercial.PolicyUsers
		want := 0
		if kind == "agent" {
			want = 1
		}
		if json.Unmarshal(res.Body.Bytes(), &users) != nil || len(users.Data) != 2 || users.Data[want].Account.Email != "user@example.org" || users.Pagination == nil || users.Pagination.Total != 7 {
			t.Fatal(users)
		}
		path := base + "/users/" + member + "/access-policies"
		f.expect("PUT", path, `{"account_ids":null}`, jar, 422)
		f.expect("PUT", path, `{"access_policy_ids":null}`, jar, 200)
	}
}
