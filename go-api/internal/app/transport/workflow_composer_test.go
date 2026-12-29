package transport_test

import (
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func nodeEditor(t *testing.T, f *fixture) (string, string, string) {
	t.Helper()
	app := f.call("POST", "/apps", `{"mode":"workflow","name":"Agent flow"}`, 201)["id"].(string)
	workflow := uuid.NewString()
	pgtest.Exec(t, f.db, `INSERT INTO workflows(id,tenant_id,app_id,type,version,graph,features,created_by,updated_at)
 VALUES($1,$2,$3,'workflow','draft',$4,'{}',$5,now())`, workflow, f.tenant, app,
		`{"nodes":[{"id":"start","data":{"type":"start"}},{"id":"writer","data":{"title":"Writer","type":"agent","version":"2","agent_node_kind":"dify_agent"}}],"edges":[{"source":"start","target":"writer"}]}`, f.account)
	return app, workflow, "/apps/" + app + "/workflows/draft/nodes/writer/agent-composer"
}

func TestWorkflowComposerImpact(t *testing.T) {
	f := setup(t)
	app, workflow, path := nodeEditor(t, f)
	empty := `{"variant":"workflow","save_strategy":"node_job_only","node_job":{}}`
	if got := f.call("POST", path+"/validate", empty, 200); got["result"] != "success" {
		t.Fatal(got)
	}
	if got := f.call("POST", path+"/impact", empty, 200); got["current_snapshot_id"] != nil || got["workflow_node_count"] != float64(0) {
		t.Fatal(got)
	}
	agent := f.call("POST", "/agent", `{"name":"Writer"}`, 201)["id"].(string)
	snapshot := f.call("GET", "/agent/"+agent+"/composer", "", 200)["active_config_snapshot"].(map[string]any)["id"].(string)
	exec := func(tenant, node, kind string, pin any) {
		t.Helper()
		pgtest.Exec(t, f.db, `INSERT INTO workflow_agent_node_bindings(tenant_id,app_id,workflow_id,node_id,binding_type,agent_id,node_job_config,workflow_version,current_snapshot_id)
 VALUES($1,$2,$3,$4,$5,$6,'{}','draft',$7)`, tenant, app, workflow, node, kind, agent, pin)
	}
	exec(f.tenant, "frozen", "inline_agent", snapshot)
	exec(f.tenant, "roster", "roster_agent", nil)
	exec(f.tenant, "different", "inline_agent", uuid.NewString())
	exec(uuid.NewString(), "elsewhere", "inline_agent", snapshot)
	got := f.call("POST", path+"/impact", `{"variant":"workflow","save_strategy":"node_job_only","binding":{"binding_type":"roster_agent","current_snapshot_id":"`+snapshot+`"}}`, 200)
	refs := got["bindings"].([]any)
	if len(refs) != 2 || refs[0].(map[string]any)["node_id"] != "frozen" || refs[1].(map[string]any)["node_id"] != "roster" {
		t.Fatal(got)
	}
	f.call("POST", path+"/validate", `{"variant":"workflow","save_strategy":"node_job_only","agent_soul":{"config_files":[{"name":"absent","file_kind":"upload_file","is_missing":true}]}}`, 400)
	pgtest.Exec(t, f.db, "UPDATE apps SET mode='chat' WHERE id=$1", app)
	f.call("POST", path+"/validate", empty, 404)
	f.call("POST", path+"/impact", empty, 404)
}
