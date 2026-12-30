package acceptance_test

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestWorkspaceCleanupJourney(t *testing.T) {
	ctx, db := t.Context(), pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.env = append(d.env, "INNER_API=true", "INNER_API_KEY=admin", "INNER_API_KEY_FOR_PLUGIN=plugin")
	stop := d.start("api")
	d.Login()
	app, _ := d.publish(graphLLM)
	other := uuid.NewString()
	exec := func(q string, args ...any) { t.Helper(); pgtest.Exec(t, db, q, args...) }
	exec("INSERT INTO tenants(id,name) VALUES ($1,'Other')", other)
	exec(`INSERT INTO apps(id,tenant_id,name,mode,enable_api,enable_site) VALUES(gen_random_uuid(),$1,'Preserve','chat',true,true)`, other)
	exec(`INSERT INTO datasets(id,tenant_id,name,created_by) VALUES(gen_random_uuid(),$1,'A',$3),(gen_random_uuid(),$2,'B',$3)`, d.Tenant, other, d.Account)
	exec(`INSERT INTO agents(id,tenant_id,name,description,role,scope,source) VALUES
 (gen_random_uuid(),$1,'A','','','roster','agent_app'),(gen_random_uuid(),$2,'B','','','roster','agent_app')`, d.Tenant, other)
	exec(`CREATE FUNCTION deny_delete() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN RAISE EXCEPTION 'synthetic deletion error'; END;$$`)
	exec("CREATE TRIGGER deny_delete BEFORE DELETE ON apps FOR EACH ROW EXECUTE FUNCTION deny_delete()")
	call := func(key string, status int) {
		t.Helper()
		data, _ := d.service("", "DELETE", "/inner/api/enterprise/workspace/"+d.Tenant+"/resources", nil, status, map[string]string{"X-Inner-Api-Key": key})
		if status == 202 {
			var result object
			if err := json.Unmarshal(data, &result); err != nil || result["message"] != "workspace resource cleanup accepted." {
				t.Fatal(string(data), err)
			}
		}
	}
	check := func(q string, args ...any) bool {
		t.Helper()
		var ok bool
		if err := db.QueryRow(ctx, q, args...).Scan(&ok); err != nil {
			t.Fatal(err)
		}
		return ok
	}
	call("plugin", 401)
	if !check("SELECT EXISTS(SELECT FROM datasets WHERE tenant_id=$1)", d.Tenant) {
		t.Fatal("plugin key authorized cleanup")
	}
	call("admin", 500)
	if !check(`SELECT EXISTS(SELECT FROM apps WHERE id=$1)
 AND NOT EXISTS(SELECT FROM datasets WHERE tenant_id=$2)
 AND EXISTS(SELECT FROM agents WHERE tenant_id=$2 AND status='archived')`, app, d.Tenant) {
		t.Fatal("independent resources failed to commit")
	}
	exec("DROP TRIGGER deny_delete ON apps")
	call("admin", 202)
	call("admin", 202)
	if !check(`SELECT NOT EXISTS(SELECT FROM apps WHERE id=$1)
 AND (SELECT count(*) FROM go_app_deletions WHERE app_id=$1)=1
 AND (SELECT count(*) FROM go_agent_collection WHERE tenant_id=$2 AND kind='agent')=1`, app, d.Tenant) {
		t.Fatal("retry did not queue each resource exactly once")
	}
	stop()
	d.start("worker")
	d.await("retired applications and agents", func() bool {
		return check(`SELECT NOT EXISTS(SELECT FROM go_app_deletions WHERE tenant_id=$1)
 AND NOT EXISTS(SELECT FROM agents WHERE tenant_id=$1)
 AND NOT EXISTS(SELECT FROM go_agent_collection WHERE tenant_id=$1)
 AND NOT EXISTS(SELECT FROM workflows WHERE tenant_id=$1)`, d.Tenant)
	})
	if !check(`SELECT EXISTS(SELECT FROM tenants WHERE id=$1)
 AND EXISTS(SELECT FROM tenant_account_joins WHERE tenant_id=$1 AND account_id=$2)
 AND EXISTS(SELECT FROM apps WHERE tenant_id=$3)
 AND EXISTS(SELECT FROM datasets WHERE tenant_id=$3)
 AND EXISTS(SELECT FROM agents WHERE tenant_id=$3 AND status='active')`, d.Tenant, d.Account, other) {
		t.Fatal("affected membership or other tenant")
	}
}
