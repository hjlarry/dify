package acceptance_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestRetryResourceAccessCommand(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	tenant, owner, late, gone := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	app, agent, dataset, other := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec := func(q string, args ...any) { t.Helper(); pgtest.Exec(t, db, q, args...) }
	const command = "rbac-retry-resource-access"
	const due = "custom:go:resource_access:due"
	exec(`INSERT INTO tenant_account_joins(tenant_id,account_id,role) VALUES($1,$2,'owner'),($1,$3,'normal')`, tenant, owner, gone)
	exec(`INSERT INTO apps(id,tenant_id,name,mode,enable_site,enable_api) VALUES($1,$2,'test','chat',true,true),($3,gen_random_uuid(),'other','chat',true,true)`, app, tenant, other)
	exec(`INSERT INTO agents(id,tenant_id,name,description,role,scope,source) VALUES($1,$2,'a','','','roster','agent_app')`, agent, tenant)
	exec(`INSERT INTO datasets(id,tenant_id,name,created_by) VALUES($1,$2,'dataset',$3)`, dataset, tenant, owner)
	var mu sync.Mutex
	owners := map[string]string{app: "app", agent: "agent", dataset: "dataset"}
	members := map[string]map[string]bool{app: {}, agent: {}}
	calls := 0
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		calls++
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Enterprise-Api-Secret-Key") != "test-enterprise" || r.Header.Get("X-Inner-Tenant-Id") != tenant || r.Header.Get("X-Inner-Account-Id") != owner || r.Method != "POST" {
			t.Error("wrong access scope")
			http.Error(w, "scope", http.StatusForbidden)
			return
		}
		if r.URL.Path == "/inner/api/rbac/whitelist/configs" {
			var body struct{ Resources []map[string]string }
			if json.NewDecoder(r.Body).Decode(&body) != nil || len(body.Resources) != 1 {
				t.Error("resources")
				return
			}
			item := body.Resources[0]
			id := item["resource_id"]
			if owners[id] != item["resource_type"] || owners[id] == "" {
				t.Error("resource scope")
			}
			_ = json.NewEncoder(w).Encode(object{"data": []object{{"resource_type": owners[id], "resource_id": id, "automatic_include_workspace_members": id != dataset}}})
			return
		}
		var body struct {
			Data []struct {
				Accounts []string `json:"account_ids"`
				Policy   string   `json:"policy_id"`
				App      string   `json:"app_id"`
				Agent    string   `json:"agent_id"`
			}
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || len(body.Data) != 1 {
			t.Error("batch")
			return
		}
		entry := body.Data[0]
		id := entry.App + entry.Agent
		if members[id] == nil || entry.Policy != "default" || len(entry.Accounts) > 500 || r.URL.Path != "/inner/api/rbac/"+owners[id]+"s/whitelist/members/batch" {
			t.Error("unexpected access write", r.URL.Path)
			return
		}
		for _, account := range entry.Accounts {
			if members[id][account] {
				t.Error("duplicate member")
			}
			members[id][account] = true
		}
		_ = json.NewEncoder(w).Encode(object{})
	}))
	defer api.Close()
	d.env = append(d.env, "REDIS_KEY_PREFIX=custom", "ENTERPRISE_API_SECRET_KEY=test-enterprise", "RBAC_ENABLED=true", "ENTERPRISE_RBAC_API_URL="+api.URL)
	d.operatorCommand(false, "", command, "--tenant-id", other)
	d.operatorCommand(false, "", command, "--tenant-id", tenant, "--resource-type", "unsupported")
	out := d.run("worker", command, "--tenant-id", tenant, "--resource-type", "app", "--dry-run")
	if !strings.Contains(out, app) || strings.Contains(out, agent) || strings.Contains(out, other) || d.cache.Exists(due) {
		t.Fatal(out)
	}
	out = d.run("worker", command, "--tenant-id", tenant)
	if ids, err := d.cache.ZMembers(due); err != nil || len(ids) != 3 || !strings.Contains(out, `"total":3`) {
		t.Fatal(out, err, len(ids))
	}
	exec(`DELETE FROM tenant_account_joins WHERE account_id=$1`, gone)
	exec(`INSERT INTO tenant_account_joins(tenant_id,account_id) SELECT $1,gen_random_uuid() FROM generate_series(1,499)`, tenant)
	exec(`INSERT INTO tenant_account_joins(tenant_id,account_id) VALUES($1,$2)`, tenant, late)
	stop := d.start("worker")
	d.await("resource access queue settlement", func() bool { return !d.cache.Exists(due) })
	stop()
	exec(`INSERT INTO apps(tenant_id,name,mode,enable_site,enable_api)
 SELECT $1,n::text,'chat',true,true FROM generate_series(1,500)n`, tenant)
	out = d.run("worker", command, "--tenant-id", tenant, "--resource-type", "app", "--dry-run")
	if !strings.Contains(out, `"total":501`) || d.cache.Exists(due) {
		t.Fatal("resource page boundary")
	}
	mu.Lock()
	defer mu.Unlock()
	if calls != 9 {
		t.Fatal("config and append calls", calls)
	}
	for _, ids := range members {
		if len(ids) != 501 || !ids[owner] || !ids[late] || ids[gone] {
			t.Fatal("old or incomplete membership", len(ids))
		}
	}
}
