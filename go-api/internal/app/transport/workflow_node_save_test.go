package transport_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func nodeSaveRequest(t *testing.T, raw string) domain.AgentComposer {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal([]byte(raw), &body); err != nil {
		t.Fatal(err)
	}
	c, err := domain.ParseAgentComposer(body, true)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestWorkflowComposerNodeSave(t *testing.T) {
	f := setup(t)
	app, _, path := nodeEditor(t, f)
	sc := domain.Scope{Tenant: f.tenant, Account: f.account, App: app}
	save := func(c domain.AgentComposer) (domain.View, error) {
		return f.store.SaveNodeJob(t.Context(), sc, "writer", c, domain.Filter{Unrestricted: true})
	}
	initial := nodeSaveRequest(t, `{"variant":"workflow","save_strategy":"node_job_only","node_job":{"workflow_prompt":"hello"},"agent_soul":{"config_note":"initial"}}`)
	out, err := save(initial)
	if err != nil {
		t.Fatal(err)
	}
	read := func() map[string]any { t.Helper(); return f.call("GET", path, "", 200) }
	first := read()
	if first["config_revision"] != out["config_revision"] || first["hidden_app_backed"] != true || first["node_job"].(map[string]any)["workflow_prompt"] != "hello" {
		t.Fatal(first)
	}
	id := first["agent"].(map[string]any)["id"].(string)
	version := first["active_config_snapshot"].(map[string]any)["id"].(string)
	pgtest.Exec(t, f.db, `INSERT INTO agent_config_drafts(id,tenant_id,agent_id,draft_type,draft_owner_key,config_snapshot,base_snapshot_id) VALUES(gen_random_uuid(),$1,$2,'draft','',$3,$4)`, f.tenant, id, `{"config_files":[{"name":"ref","file_kind":"upload_file","is_missing":true}]}`, version)
	done := make(chan error, 2)
	for _, note := range []string{"editor one", "editor two"} {
		c := nodeSaveRequest(t, `{"variant":"workflow","save_strategy":"node_job_only","expected_config_revision":"`+first["config_revision"].(string)+`","agent_soul":{"config_note":"`+note+`"}}`)
		go func() { _, err := save(c); done <- err }()
	}
	ok, conflicts := 0, 0
	for range 2 {
		if err := <-done; err == nil {
			ok++
		} else if errors.Is(err, domain.ErrAgentChanged) {
			conflicts++
		} else {
			t.Fatal(err)
		}
	}
	if ok != 1 || conflicts != 1 {
		t.Fatal(ok, conflicts)
	}
	second := read()
	soul := second["agent_soul"].(map[string]any)
	if soul["config_note"] == "initial" || len(soul["config_files"].([]any)) != 1 || second["node_job"].(map[string]any)["workflow_prompt"] != "hello" {
		t.Fatal(second)
	}
	child := f.call("POST", "/agent", `{"name":"Child"}`, 201)["id"].(string)
	previewTarget(t, f, child)
	add := `{"variant":"workflow","save_strategy":"add_call_agent","candidate_agent_id":"` + child + `","candidate_kind":"dify","expected_config_revision":"` + second["config_revision"].(string) + `","idempotency_key":"add-child"}`
	if _, err := f.store.SaveNodeJob(t.Context(), sc, "writer", nodeSaveRequest(t, add), domain.Filter{}); !errors.Is(err, domain.ErrCallTarget) {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := save(nodeSaveRequest(t, add)); err != nil {
			t.Fatal(err)
		}
	}
	last := read()
	if len(last["agent_soul"].(map[string]any)["call_agents"].([]any)) != 1 || last["node_job"].(map[string]any)["workflow_prompt"] != "hello" {
		t.Fatal(last)
	}
	var count int
	var rebased bool
	if err := f.db.QueryRow(t.Context(), `SELECT count(*),bool_or(d.base_snapshot_id=s.id AND s.id=a.active_config_snapshot_id AND d.config_snapshot::jsonb=s.config_snapshot::jsonb AND s.config_snapshot::jsonb#>>'{config_files,0,name}'='ref')
 FROM agents a JOIN agent_config_snapshots s ON a.id=s.agent_id JOIN agent_config_drafts d ON a.id=d.agent_id WHERE a.id=$1`, id).Scan(&count, &rebased); err != nil || count != 3 || !rebased {
		t.Fatal(count, rebased, err)
	}
}

func TestWorkflowComposerSaveVersion(t *testing.T) {
	f := setup(t)
	app, w, path := nodeEditor(t, f)
	sc := domain.Scope{Tenant: f.tenant, App: app, Account: f.account}
	visible := domain.Filter{Unrestricted: true}
	save := func(strategy, rev, soul string) (domain.View, error) {
		c := nodeSaveRequest(t, `{"variant":"workflow","save_strategy":"`+strategy+`","soul_lock":{"locked":false},"expected_config_revision":"`+rev+`","agent_soul":`+soul+`}`)
		return f.store.SaveNodeVersion(t.Context(), sc, "writer", c, visible)
	}
	seed := nodeSaveRequest(t, `{"variant":"workflow","save_strategy":"node_job_only","agent_soul":{"config_note":"before"}}`)
	old, err := f.store.SaveNodeJob(t.Context(), sc, "writer", seed, visible)
	if err != nil {
		t.Fatal(err)
	}
	rev := old["config_revision"].(string)
	saved, err := save("save_as_new_version", rev, configuredAgent)
	if err != nil {
		t.Fatal(err)
	}
	if saved["config_revision"] == rev {
		t.Fatal(saved)
	}
	if _, err = save("save_to_current_version", rev, configuredAgent); !errors.Is(err, domain.ErrAgentChanged) {
		t.Fatal(err)
	}
	var previous string
	if err = f.db.QueryRow(t.Context(), `SELECT previous_snapshot_id::text FROM agent_config_revisions WHERE operation='save_new_version' AND tenant_id=$1`, f.tenant).Scan(&previous); err != nil {
		t.Fatal(err)
	}
	first := f.call("GET", path+"?snapshot_id="+previous, "", 200)
	if first["agent_soul"].(map[string]any)["config_note"] != "before" {
		t.Fatal(first)
	}
	agent := f.call("POST", "/agent", `{"name":"Shared"}`, 201)["id"].(string)
	root := "/agent/" + agent
	f.call("PUT", root+"/composer", composerBody(configuredAgent), 200)
	head := f.call("POST", root+"/publish", "{}", 200)
	pgtest.Exec(t, f.db, `UPDATE workflow_agent_node_bindings SET binding_type='roster_agent',agent_id=$2,current_snapshot_id=$3 WHERE workflow_id=$1`, w, agent, head["active_config_snapshot_id"])
	rev = f.call("GET", path, "", 200)["config_revision"].(string)
	if _, err = save("save_to_current_version", rev, `{"allow_temporary_agents":true}`); err == nil || err.Error() != "Edit delegation settings in the source Agent Composer." {
		t.Fatal(err)
	}
	saved, err = save("save_to_current_version", rev, configuredAgent)
	if err != nil {
		t.Fatal(err)
	}
	current := f.call("GET", root+"/composer", "", 200)
	if saved["config_revision"] != current["config_revision"] || current["active_config_snapshot"].(map[string]any)["id"] == head["active_config_snapshot_id"] {
		t.Fatal(current)
	}
	next := f.call("PUT", root+"/composer", sharedBody(`{"allow_temporary_agents":true}`, current["config_revision"].(string)), 200)
	if _, err = save("save_as_new_version", next["config_revision"].(string), configuredAgent); !errors.Is(err, domain.ErrAgentChanged) {
		t.Fatal(err)
	}
}

func TestWorkflowComposerDisplacedInline(t *testing.T) {
	f := setup(t)
	for _, retained := range []bool{true, false} {
		app, w, path := nodeEditor(t, f)
		sc := domain.Scope{Tenant: f.tenant, Account: f.account, App: app}
		create := nodeSaveRequest(t, `{"variant":"workflow","save_strategy":"node_job_only","agent_soul":{}}`)
		if _, err := f.store.SaveNodeJob(t.Context(), sc, "writer", create, domain.Filter{Unrestricted: true}); err != nil {
			t.Fatal(err)
		}
		state := f.call("GET", path, "", 200)
		agent := state["agent"].(map[string]any)["id"].(string)
		backing := state["backing_app_id"].(string)
		if retained {
			pgtest.Exec(t, f.db, `WITH live AS (
 INSERT INTO workflows(id,tenant_id,app_id,type,version,graph,features,created_by,updated_at)
 SELECT gen_random_uuid(),tenant_id,app_id,type,'historic',graph,features,created_by,now() FROM workflows WHERE id=$1 RETURNING *)
 INSERT INTO workflow_agent_node_bindings(id,tenant_id,app_id,workflow_id,workflow_version,node_id,binding_type,agent_id,current_snapshot_id,node_job_config)
 SELECT gen_random_uuid(),b.tenant_id,b.app_id,l.id,l.version,b.node_id,b.binding_type,b.agent_id,b.current_snapshot_id,b.node_job_config FROM workflow_agent_node_bindings b CROSS JOIN live l WHERE b.workflow_id=$1`, w)
		}
		draft := "/apps/" + app + "/workflows/draft"
		hash := f.call("GET", draft, "", 200)["hash"].(string)
		f.call("POST", draft, `{"graph":`+draftGraph+`,"features":{},"hash":"`+hash+`"}`, 200)
		var active, runtime, draftRef bool
		if err := f.db.QueryRow(t.Context(), `SELECT g.status='active',exists(SELECT 1 FROM apps WHERE id=$2),exists(SELECT 1 FROM workflow_agent_node_bindings WHERE agent_id=g.id AND workflow_version='draft') FROM agents g WHERE id=$1`, agent, backing).Scan(&active, &runtime, &draftRef); err != nil || active != retained || runtime != retained || draftRef {
			t.Fatal(retained, active, runtime, draftRef, err)
		}
	}
}

func TestWorkflowComposerSaveRoster(t *testing.T) {
	f := setup(t)
	app, _, path := nodeEditor(t, f)
	sc := domain.Scope{Tenant: f.tenant, Account: f.account, App: app}
	vis := domain.Filter{Unrestricted: true}
	f.call("PUT", path, composerBody(configuredAgent), 400)
	f.call("PUT", path, `{"variant":"workflow","save_strategy":"save_to_roster"}`, 400)
	initial := f.call("PUT", path, `{"variant":"workflow","save_strategy":"node_job_only","node_job":{"workflow_prompt":"keep"},"agent_soul":`+configuredAgent+`}`, 200)
	id := initial["agent"].(map[string]any)["id"].(string)
	promote := `{"variant":"workflow","save_strategy":"save_to_roster","new_agent_name":"Promoted","role":"lead","version_note":"ready"}`
	req := nodeSaveRequest(t, promote)
	src, err := f.store.PrepareNodeRoster(t.Context(), sc, "writer", req, vis)
	if err != nil {
		t.Fatal(err)
	}
	f.call("PUT", path, `{"variant":"workflow","save_strategy":"save_as_new_version","soul_lock":{"locked":false},"agent_soul":`+configuredAgent+`}`, 200)
	if _, _, err = f.store.SaveNodeRoster(t.Context(), sc, "writer", req, vis, src); !errors.Is(err, domain.ErrAgentChanged) {
		t.Fatal(err)
	}
	saved := f.call("POST", path+"/save-to-roster", promote, 200)
	current := saved["agent"].(map[string]any)
	roster := current["id"].(string)
	if current["role"] != "lead" || current["name"] != "Promoted" || saved["node_job"].(map[string]any)["workflow_prompt"] != "keep" || saved["validation"] == nil || saved["binding"].(map[string]any)["binding_type"] != "roster_agent" {
		t.Fatal(saved)
	}
	var archived bool
	if err = f.db.QueryRow(t.Context(), `SELECT status='archived' FROM agents WHERE id=$1`, id).Scan(&archived); err != nil || !archived {
		t.Fatal(err, archived)
	}
	f.call("POST", path+"/save-to-roster", promote, 409)
	view := f.call("GET", "/agent/"+roster+"/composer", "", 200)
	if view["active_config_snapshot"].(map[string]any)["version"] != float64(2) || view["agent_soul"].(map[string]any)["model"] == nil {
		t.Fatal(view)
	}
	fresh := f.call("PUT", path, `{"variant":"workflow","save_strategy":"save_as_new_agent","soul_lock":{"locked":false},"new_agent_name":"New agent","agent_soul":`+configuredAgent+`}`, 200)
	if fresh["agent"].(map[string]any)["id"] == roster || fresh["agent"].(map[string]any)["name"] != "New agent" {
		t.Fatal(fresh)
	}
	var count int
	if err = f.db.QueryRow(t.Context(), `SELECT count(*) FROM apps WHERE tenant_id=$1 AND name='Promoted'`, f.tenant).Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
}
