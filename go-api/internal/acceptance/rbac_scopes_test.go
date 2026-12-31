package acceptance_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestWhitelistScopeMigration(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	tenant, owner, admin, custom, member, maintainer := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	app, ds, other := uuid.NewString(), uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, db, `INSERT INTO tenant_account_joins(tenant_id,account_id,role) VALUES
 ($1,$2,'owner'),($1,$3,'normal'),($1,$4,'admin'),($1,$5,'normal')`, tenant, owner, admin, custom, member)
	pgtest.Exec(t, db, `INSERT INTO apps(id,tenant_id,name,mode,enable_site,enable_api) VALUES
 ($1,$2,'app','chat',true,true),($3,gen_random_uuid(),'other','chat',true,true)`, app, tenant, other)
	pgtest.Exec(t, db, `INSERT INTO datasets(id,tenant_id,name,created_by,maintainer) VALUES($1,$2,'ds',$3,$4)`, ds, tenant, owner, maintainer)
	var mu sync.Mutex
	scopes := map[string]string{app: "only_me", ds: "specific"}
	var toggles, policies, checks int
	reject := true
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("X-Inner-Tenant-Id") != tenant {
			t.Error("foreign tenant")
		}
		q := r.URL.Query()
		actor := owner
		if q.Has("dataset_id") {
			actor = maintainer
		}
		if r.Header.Get("X-Inner-Account-Id") != actor {
			t.Error("wrong actor")
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /inner/api/rbac/apps/whitelist", "GET /inner/api/rbac/datasets/whitelist":
			id := q.Get("app_id") + q.Get("dataset_id")
			if scopes[id] == "" {
				t.Errorf("unknown resource %s", id)
			}
			_ = json.NewEncoder(w).Encode(object{"scope": scopes[id], "automatic_include_workspace_members": scopes[id] == "all", "account_ids": []string{"z", "a", "z"}})
		case "PUT /inner/api/rbac/apps/whitelist":
			var data map[string]bool
			if q.Get("app_id") != app || json.NewDecoder(r.Body).Decode(&data) != nil || !data["automatic_include_workspace_members"] {
				t.Error(r.URL, data)
			}
			toggles++
			scopes[app] = "all"
			_ = json.NewEncoder(w).Encode(object{"automatic_include_workspace_members": true, "scope": "all"})
		case "POST /inner/api/rbac/members/rbac-roles/batch":
			checks++
			var body map[string][]string
			if json.NewDecoder(r.Body).Decode(&body) != nil || len(body["member_ids"]) != 4 {
				t.Error(body)
			}
			role := func(tag string, builtin bool) []object {
				return []object{{"id": "role", "name": "role", "role_tag": tag, "is_builtin": builtin, "category": "global_system_default"}}
			}
			_ = json.NewEncoder(w).Encode(object{owner: role("owner", true), admin: role("admin", true), member: []object{}, custom: role("admin", false)})
		case "PUT /inner/api/rbac/apps/user-access-policies":
			policies++
			var data map[string][]string
			if q.Get("app_id") != app || q.Has("account_id") || json.NewDecoder(r.Body).Decode(&data) != nil || !slices.Equal(data["access_policy_ids"], []string{"default"}) ||
				len(data["account_ids"]) != 2 || !slices.Contains(data["account_ids"], member) || !slices.Contains(data["account_ids"], custom) {
				t.Error(r.URL, data)
			}
			if reject {
				w.WriteHeader(400)
				return
			}
			_, _ = w.Write([]byte("{}"))
		default:
			t.Error("unexpected", r.Method, r.URL)
		}
	}))
	defer api.Close()
	d.env = append(d.env, "ENTERPRISE_RBAC_API_URL="+api.URL, "ENTERPRISE_API_SECRET_KEY=test", "RBAC_ENABLED=true")
	base := []string{"data-migrate", "rbac-migrate-resource-whitelist-scopes", "--tenant-id", tenant, "--batch-size=1"}
	run := func(ok bool, argv ...string) string {
		t.Helper()
		return d.operatorCommand(ok, "", append(base, argv...)...)
	}
	run(false, "--resource-id", app)
	run(false, "--resume-members", "--apply")
	run(false, "--resume-members", "--apply", "--resource-type", "dataset", "--resource-id", ds)
	out := run(true)
	if !strings.Contains(out, `"scanned":2`) || !strings.Contains(out, `"matched":1`) || !strings.Contains(out, `"legacy_account_ids":["a","z"]`) {
		t.Fatal(out)
	}
	if out = run(false, "--apply"); !strings.Contains(out, "--resume-members") || !strings.Contains(out, app) {
		t.Fatal(out)
	}
	if out = run(true, "--apply"); !strings.Contains(out, `"matched":0`) {
		t.Fatal(out)
	}
	mu.Lock()
	reject = false
	mu.Unlock()
	out = run(true, "--apply", "--resume-members", "--resource-type", "app", "--resource-id", app)
	mu.Lock()
	defer mu.Unlock()
	if toggles != 1 || policies != 2 || checks != 2 || !strings.Contains(out, `"member_batches":1`) {
		t.Fatal(toggles, policies, checks, out)
	}
}
