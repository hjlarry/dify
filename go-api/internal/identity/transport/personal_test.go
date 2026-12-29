package transport_test

import (
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

const personalPath = "/console/api/account/personal-access-token"

func TestPersonalCandidates(t *testing.T) {
	f := fixture(t)
	jar := f.setup()
	a := payload(f.expect("GET", "/identity", "", jar, 200))
	owner, tenant := a["account"].(string), a["tenant"].(string)
	second, outside := uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, f.db, "INSERT INTO tenants(id,name) VALUES ($1,'Working%'),($2,'WorkingX')", second, outside)
	pgtest.Exec(t, f.db, "INSERT INTO tenant_account_joins(tenant_id,account_id,role,current) VALUES ($1,$2,'editor',false)", second, owner)
	pgtest.Exec(t, f.db, `INSERT INTO apps(tenant_id,name,mode,enable_site,enable_api) VALUES
 ($1,'Beta','workflow',true,false),($2,'Alpha','chat',true,true),($3,'Private App','chat',true,true)`, tenant, second, outside)
	pgtest.Exec(t, f.db, `INSERT INTO datasets(tenant_id,name,created_by,maintainer,permission) VALUES
 ($1,'Charlie',$2,$2,'all_team_members'),($1,'Private Dataset',gen_random_uuid(),gen_random_uuid(),'only_me')`, second, owner)
	workspaces, resources := personalPath+"-workspaces", personalPath+"-resources"
	f.expect("GET", resources, "", nil, 401)
	if f.send("GET", resources, "", jar, false).Code != 401 {
		t.Fatal("accepted missing csrf")
	}
	req := httptest.NewRequest("GET", resources, nil)
	req.Header.Set("Authorization", "Bearer "+jar[f.auth.Config.CookieName("access_token")])
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, req)
	if w.Code != 401 {
		t.Fatal("accepted non-browser request")
	}
	list := func(path string, n int) []any {
		t.Helper()
		rec := f.expect("GET", path, "", jar, 200)
		rows, ok := payload(rec)["data"].([]any)
		if !ok || len(rows) != n || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatal(rec.Body.String())
		}
		return rows
	}
	if list(workspaces+"?keyword=%25", 1)[0].(map[string]any)["role"] != "editor" {
		t.Fatal("wrong membership")
	}
	list(workspaces+"?keyword="+outside, 0)
	first := payload(f.expect("GET", resources+"?limit=1", "", jar, 200))
	if first["has_more"] != true || first["next_cursor"] != float64(1) || first["data"].([]any)[0].(map[string]any)["display_name"] != "Alpha" {
		t.Fatal(first)
	}
	if list(resources+"?cursor=1", 2)[0].(map[string]any)["display_name"] != "Beta" {
		t.Fatal("unstable cursor")
	}
	list(resources+"?resource_type=dataset", 1)
	list(resources+"?resource_type=app", 2)
	list(resources+"?keyword=Private", 0)
	list(resources+"?keyword=working", 2)
	list(resources+"?keyword="+second, 2)
	pgtest.Exec(t, f.db, "UPDATE tenant_account_joins SET role='dataset_operator' WHERE tenant_id=$1 AND account_id=$2", second, owner)
	list(resources+"?resource_type=dataset", 0)
	pgtest.Exec(t, f.db, "INSERT INTO dataset_permissions(tenant_id,account_id,dataset_id,has_permission) SELECT tenant_id,$1,id,true FROM datasets WHERE tenant_id=$2 AND name='Charlie'", owner, second)
	list(resources+"?resource_type=dataset", 1)
	f.expect("GET", resources+"?limit=101", "", jar, 422)
	f.expect("GET", resources+"?cursor=-1", "", jar, 422)
	f.expect("GET", resources+"?resource_type=invalid", "", jar, 422)
	pgtest.Exec(t, f.db, "DELETE FROM tenant_account_joins WHERE account_id=$1 AND tenant_id=$2", owner, second)
	list(resources, 1)
	pgtest.Exec(t, f.db, "DELETE FROM tenant_account_joins WHERE account_id=$1", owner)
	list(resources, 0)
	list(workspaces, 0)
	pgtest.Exec(t, f.db, "UPDATE accounts SET status='banned' WHERE id=$1", owner)
	f.expect("GET", workspaces, "", jar, 401)
}
