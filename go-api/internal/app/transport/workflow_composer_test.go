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
	const appVariant = `{"variant":"agent_app","save_strategy":"save_to_current_version","agent_soul":{}}`
	f.call("POST", path+"/validate", appVariant, 200)
	if got := f.call("PUT", path, appVariant, 400); got["code"] != "invalid_param" {
		t.Fatal(got)
	}
	for _, tc := range []struct{ payload, code string }{
		{`{"variant":"workflow","save_strategy":"save_to_current_version","soul_lock":{"locked":true},"agent_soul":{}}`, "agent_soul_locked_error"},
		{`{"variant":"workflow","save_strategy":"node_job_only","agent_soul":{"config_files":[{"name":"absent","file_kind":"upload_file","is_missing":true}]}}`, "invalid_composer_config_error"},
	} {
		if got := f.call("POST", path+"/validate", tc.payload, 400); got["code"] != tc.code || got["status"] != float64(400) {
			t.Fatal(tc.code, got)
		}
	}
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
	pgtest.Exec(t, f.db, "UPDATE apps SET mode='chat' WHERE id=$1", app)
	f.call("POST", path+"/validate", empty, 404)
	f.call("POST", path+"/impact", empty, 404)
}

func TestWorkflowComposerRead(t *testing.T) {
	f := setup(t)
	app, w, path := nodeEditor(t, f)
	get := func(suffix string) map[string]any { t.Helper(); return f.call("GET", path+suffix, "", 200) }
	unbound := get("")
	if unbound["variant"] != "workflow" || unbound["agent"] != nil || unbound["binding"] != nil || unbound["soul_lock"].(map[string]any)["reason"] != "workflow_only_empty" || unbound["config_revision"] != "0" || unbound["debug_conversation_id"] != nil {
		t.Fatal(unbound)
	}
	f.call("GET", path+"?snapshot_id="+uuid.NewString(), "", 404)
	exec := func(s string, args ...any) { t.Helper(); pgtest.Exec(t, f.db, s, args...) }
	agent, version := uuid.NewString(), uuid.NewString()
	exec(`INSERT INTO agents(id,tenant_id,app_id,workflow_id,workflow_node_id,scope,source,name,role,description,active_config_snapshot_id)
 VALUES($1,$2,$3,$4,'writer','workflow_only','workflow','Writer','worker','',$5)`, agent, f.tenant, app, w, version)
	exec(`INSERT INTO agent_config_snapshots(id,tenant_id,agent_id,version,config_snapshot) VALUES ($1,$2,$3,1,$4)`, version, f.tenant, agent,
		`{"app_variables":[{"name":"input","type":"text"}],"config_files":[{"name":"older","file_kind":"upload_file","is_missing":true}]}`)
	exec(`INSERT INTO workflow_agent_node_bindings(tenant_id,app_id,workflow_id,node_id,binding_type,agent_id,current_snapshot_id,node_job_config,workflow_version)
 VALUES($1,$2,$3,'writer','inline_agent',$4,$5,'{"output_routes":{"enabled":true,"routes":[{"id":"left","name":"A"},{"id":"right","name":"B"}]},"declared_outputs":[{"name":"facts","type":"array"}]}','draft')`, f.tenant, app, w, agent, version)
	exec(`INSERT INTO agent_config_drafts(id,tenant_id,agent_id,draft_type,draft_owner_key,config_snapshot,base_snapshot_id)
 VALUES(gen_random_uuid(),$1,$2,'draft','',$3,$4)`, f.tenant, agent, `{"config_files":[{"name":"newer","file_kind":"upload_file","is_missing":true}]}`, version)
	first := get("")
	second := get("?snapshot_id=" + version)
	file := func(v map[string]any) any {
		s := v["agent_soul"].(map[string]any)
		if len(s["app_variables"].([]any)) != 0 {
			t.Fatal(s)
		}
		return s["config_files"].([]any)[0].(map[string]any)["name"]
	}
	if file(first) != "newer" || file(second) != "older" || first["hidden_app_backed"] != true || first["debug_conversation_id"] == nil || first["debug_conversation_id"] != second["debug_conversation_id"] {
		t.Fatal(first, second)
	}
	outputs := first["effective_declared_outputs"].([]any)
	if len(outputs) != 3 || outputs[1].(map[string]any)["name"] != "switch" || outputs[0].(map[string]any)["required"] != false {
		t.Fatal(outputs)
	}
	var hidden bool
	if err := f.db.QueryRow(t.Context(), `SELECT NOT enable_site AND NOT enable_api AND mode='agent' AND app_model_config_id IS NOT NULL
 AND NOT EXISTS(SELECT 1 FROM sites WHERE app_id=apps.id) FROM apps WHERE id=$1`, first["backing_app_id"]).Scan(&hidden); err != nil || !hidden {
		t.Fatal(err, hidden)
	}
	f.call("GET", "/apps/"+first["backing_app_id"].(string), "", 404)
	roster := f.call("POST", "/agent", `{"name":"Main"}`, 201)["id"].(string)
	exec(`UPDATE workflow_agent_node_bindings SET agent_id=$2,binding_type='roster_agent',current_snapshot_id=NULL WHERE workflow_id=$1`, w, roster)
	if v := get(""); v["agent"] != nil || v["binding"] == nil {
		t.Fatal(v)
	}
	root := "/agent/" + roster
	saved := f.call("PUT", root+"/composer", composerBody(configuredAgent), 200)
	current := f.call("POST", root+"/publish", "{}", 200)
	active := get("")
	if active["soul_lock"].(map[string]any)["locked"] != true || active["debug_conversation_id"] != nil || active["active_config_snapshot"].(map[string]any)["id"] != current["active_config_snapshot_id"] || active["config_revision"] != saved["config_revision"] {
		t.Fatal(active)
	}
	f.call("GET", path+"?snapshot_id="+version, "", 404)
}

func TestWorkflowComposerCopy(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	for _, legacy := range []bool{false, true} {
		app, w, path := nodeEditor(t, f)
		source := f.call("POST", "/agent", `{"name":"`+w+`","role":"writer"}`, 201)["id"].(string)
		root := "/agent/" + source
		f.call("PUT", root+"/composer", composerBody(configuredAgent), 200)
		skill := uuid.NewString()
		bind := func(id string) {
			t.Helper()
			pgtest.Exec(t, f.db, `INSERT INTO agent_skill_bindings(id,tenant_id,agent_id,skill_id,priority) VALUES(gen_random_uuid(),$1,$2,$3,1)`, f.tenant, source, id)
		}
		if !legacy {
			bind(skill)
		}
		version := f.call("POST", root+"/publish", "{}", 200)["active_config_snapshot_id"].(string)
		if legacy {
			bind(skill)
		} else {
			pgtest.Exec(t, f.db, `DELETE FROM agent_skill_bindings WHERE agent_id=$1`, source)
			bind(uuid.NewString())
		}
		path += "/copy-from-roster"
		pgtest.Exec(t, f.db, `INSERT INTO workflow_agent_node_bindings(tenant_id,app_id,workflow_id,node_id,binding_type,agent_id,node_job_config,workflow_version)
 VALUES($1,$2,$3,'writer','roster_agent',$4,'{"workflow_prompt":"keep"}','draft')`, f.tenant, app, w, source)
		f.call("POST", path, `{"source_agent_id":"`+uuid.NewString()+`"}`, 400)
		copy := func(version string, status int) map[string]any {
			t.Helper()
			return f.call("POST", path, `{"source_agent_id":"`+source+`","source_snapshot_id":"`+version+`","idempotency_key":"click"}`, status)
		}
		copy(uuid.NewString(), 409)
		first := copy(version, 200)
		second := copy(version, 200)
		inline := first["agent"].(map[string]any)
		id := inline["id"].(string)
		if id == source || inline["name"] != w || inline["role"] != "writer" || second["agent"].(map[string]any)["id"] != id || first["config_revision"] != second["config_revision"] || first["hidden_app_backed"] != true || first["node_job"].(map[string]any)["workflow_prompt"] != "keep" {
			t.Fatal(first, second)
		}
		f.call("POST", path, `{"source_agent_id":"`+source+`"}`, 400)
		var found string
		if err := f.db.QueryRow(ctx, `SELECT s.skill_id::text FROM agent_skill_binding_snapshots s JOIN agent_skill_bindings b USING (tenant_id,agent_id,skill_id) WHERE s.agent_id=$1 AND s.priority=0 AND b.priority=0 AND s.config_snapshot_id=$2`, id, first["active_config_snapshot"].(map[string]any)["id"]).Scan(&found); err != nil || found != skill {
			t.Fatal(found, err)
		}
	}
}
