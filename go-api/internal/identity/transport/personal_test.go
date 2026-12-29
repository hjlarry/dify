package transport_test

import (
	"net/http/httptest"
	"strings"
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

func TestPersonalTokenDetailsAndRevoke(t *testing.T) {
	f := fixture(t)
	jar := f.setup()
	a := payload(f.expect("GET", "/identity", "", jar, 200))
	owner, tenant := a["account"].(string), a["tenant"].(string)
	app, token, other, expired := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, f.db, `INSERT INTO apps(id,tenant_id,name,mode,enable_site,enable_api) VALUES ($1,$2,'Current','workflow',true,false)`, app, tenant)
	pgtest.Exec(t, f.db, `INSERT INTO personal_access_tokens(id,account_id,name,secret_digest,secret_last_four,resource_scope_mode,workspace_scope_mode,version,expires_at) VALUES
 ($1,$2,'First','never-expose','test','selected','selected',1,NULL),
 ($3,gen_random_uuid(),'Other','outside','test','all','all',1,NULL),
 ($4,$2,'Expired','old-digest','test','all','none',2,now())`, token, owner, other, expired)
	pgtest.Exec(t, f.db, `INSERT INTO personal_access_token_resources(id,token_id,resource_type,resource_id,workspace_id,workspace_name_snapshot,display_name_snapshot)
 VALUES(gen_random_uuid(),$1,'app',$2,$3,'Before','Original')`, token, app, tenant)
	pgtest.Exec(t, f.db, `INSERT INTO personal_access_token_workspaces(id,token_id,workspace_id,display_name_snapshot)
 VALUES(gen_random_uuid(),$1,$2,'Before')`, token, tenant)
	const base = personalPath + "s"
	get := func(id string) map[string]any {
		t.Helper()
		r := f.expect("GET", base+"/"+id, "", jar, 200)
		if strings.Contains(r.Body.String(), "never-expose") || strings.Contains(r.Body.String(), "secret_digest") || r.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("unexpected secret or cache policy")
		}
		return payload(r)
	}
	list := payload(f.expect("GET", base+"?limit=1", "", jar, 200))
	if list["total"] != float64(2) || list["has_more"] != true {
		t.Fatal(list)
	}
	f.expect("GET", base+"/"+other, "", jar, 404)
	f.expect("DELETE", base+"/"+other, "", jar, 404)
	view := get(token)
	if view["resources"].([]any)[0].(map[string]any)["display_name"] != "Current" || view["token"].(map[string]any)["status"] != "active" || view["workspaces"].([]any)[0].(map[string]any)["role"] != "owner" {
		t.Fatal(view)
	}
	if get(expired)["token"].(map[string]any)["status"] != "expired" {
		t.Fatal("lost expiration")
	}
	pgtest.Exec(t, f.db, "DELETE FROM tenant_account_joins WHERE account_id=$1", owner)
	pgtest.Exec(t, f.db, "UPDATE apps SET name='Private' WHERE id=$1", app)
	view = get(token)
	meta := view["token"].(map[string]any)
	if meta["status"] != "access_issue" || meta["unavailable_count"] != float64(2) || view["resources"].([]any)[0].(map[string]any)["display_name"] != "Original" || view["workspaces"].([]any)[0].(map[string]any)["role"] != nil {
		t.Fatal(view)
	}
	for range 2 {
		f.expect("DELETE", base+"/"+token, "", jar, 204)
	}
	f.expect("GET", base+"/"+token, "", jar, 404)
	if payload(f.expect("GET", base, "", jar, 200))["total"] != float64(1) {
		t.Fatal("revoked token still listed")
	}
}
