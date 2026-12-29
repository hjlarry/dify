package transport_test

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/commercial"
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
