package transport_test

import (
	"context"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestAgentRosterPersonalDraft(t *testing.T) {
	f := setup(t)
	agent := f.call("POST", "/agent", `{"name":"Builder"}`, 201)["id"].(string)
	path := "/agent/" + agent + "/build-draft"
	f.call("GET", path, "", 404)
	f.call("DELETE", path, "", 200)
	f.call("POST", path+"/checkout", `{"force":{}}`, 400)
	sc := domain.Scope{Tenant: f.tenant, Agent: agent, Account: uuid.NewString()}
	// Concurrent first checkout creates one shared draft and one personal draft per account.
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Go(func() {
			if _, err := f.store.CheckoutBuild(t.Context(), sc, false); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	f.call("GET", path, "", 404)
	first := f.call("POST", path+"/checkout", "{}", 200)
	info := first["draft"].(map[string]any)
	id := info["id"].(string)
	if first["variant"] != "agent_app" || info["draft_type"] != "debug_build" || info["agent_id"] != agent || info["account_id"] != f.account || info["base_snapshot_id"] == nil || info["created_by"] != f.account || info["updated_at"] == nil {
		t.Fatal(first)
	}
	pgtest.Exec(t, f.db, `UPDATE agent_config_drafts SET config_snapshot=CASE WHEN account_id IS NULL THEN '{"config_note":"team"}' ELSE '{"config_note":"mine"}' END WHERE agent_id=$1`, agent)
	if got := f.call("POST", path+"/checkout", `{}`, 200)["agent_soul"].(map[string]any); got["config_note"] != "mine" {
		t.Fatal(got)
	}
	forced := f.call("POST", path+"/checkout", `{"force":true}`, 200)
	if forced["draft"].(map[string]any)["id"] != id || forced["agent_soul"].(map[string]any)["config_note"] != "team" {
		t.Fatal(forced)
	}
	pgtest.Exec(t, f.db, `UPDATE agent_config_drafts SET config_snapshot='{"config_files":[{"file_kind":"upload_file","file_id":"14496ea5-df61-4550-92e0-e03410d17451"}]}' WHERE agent_id=$1 AND account_id IS NULL`, agent)
	f.call("POST", path+"/checkout", `{"force":true}`, 400)
	if got := f.call("GET", path, "", 200)["agent_soul"].(map[string]any); got["config_note"] != "team" {
		t.Fatal(got)
	}
	f.call("DELETE", path, "", 200)
	f.call("GET", path, "", 404)
	var count int
	if err := f.db.QueryRow(t.Context(), "SELECT count(*) FROM agent_config_drafts WHERE agent_id=$1", agent).Scan(&count); err != nil || count != 2 {
		t.Fatal(count, err)
	}
	if other, err := f.store.BuildDraft(t.Context(), sc); err != nil || string(other.Soul) != `{"config_note":"mine"}` {
		t.Fatal(other, err)
	}
}

func attachBuild(t *testing.T, f *fixture, agent, app, draft string) (string, string) {
	t.Helper()
	w, b := uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, f.db, `INSERT INTO agent_workspaces(id,tenant_id,app_id,owner_type,owner_id,owner_scope_key,backend_workspace_ref)
 VALUES($1,$2,$3,'build_draft',$4,'root','workspace')`, w, f.tenant, app, draft)
	pgtest.Exec(t, f.db, `INSERT INTO agent_workspace_bindings(id,tenant_id,app_id,workspace_id,agent_id,agent_config_version_id,agent_config_version_kind,backend_binding_ref)
 VALUES($1,$2,$3,$4,$5,$6,'build_draft','binding')`, b, f.tenant, app, w, agent, draft)
	pgtest.Exec(t, f.db, "UPDATE agent_config_drafts SET agent_workspace_binding_id=$1 WHERE id=$2", b, draft)
	return w, b
}

func TestAgentRosterBuildRefresh(t *testing.T) {
	f := setup(t)
	created := f.call("POST", "/agent", `{"name":"Builder"}`, 201)
	agent, app := created["id"].(string), created["app_id"].(string)
	path := "/agent/" + agent + "/build-draft"
	refresh := "/agent/" + agent + "/debug-conversation/refresh"
	id := f.call("POST", path+"/checkout", "{}", 200)["draft"].(map[string]any)["id"].(string)
	w, b := attachBuild(t, f, agent, app, id)
	pgtest.Exec(t, f.db, "UPDATE agent_workspaces SET owner_id=$1 WHERE id=$2", uuid.NewString(), w)
	if bad := f.call("POST", refresh, "", 404); bad["code"] != "agent_build_sandbox_not_found" {
		t.Fatal(bad)
	}
	if got := f.call("GET", "/agent/"+agent, "", 200); got["debug_conversation_id"] != created["debug_conversation_id"] {
		t.Fatal(got)
	}
	pgtest.Exec(t, f.db, "UPDATE agent_workspaces SET owner_id=$1 WHERE id=$2", id, w)
	pgtest.Exec(t, f.db, "UPDATE agent_workspace_bindings SET base_home_snapshot_id=$1 WHERE id=$2", uuid.NewString(), b)
	f.call("POST", path+"/checkout", `{"force":true}`, 404)
	f.call("DELETE", path, "", 404)
	f.call("GET", path, "", 200)
	out := f.call("POST", refresh, "", 200)
	if out["debug_conversation_id"] == created["debug_conversation_id"] || out["debug_conversation_has_messages"] != false || out["debug_conversation_message_count"] != float64(0) {
		t.Fatal(out)
	}
	var retired bool
	if err := f.db.QueryRow(t.Context(), `SELECT w.status='retired' AND w.active_guard IS NULL AND b.status='retired' AND d.agent_workspace_binding_id IS NULL
 FROM agent_workspaces w JOIN agent_workspace_bindings b ON b.workspace_id=w.id JOIN agent_config_drafts d ON d.id=w.owner_id WHERE b.id=$1`, b).Scan(&retired); err != nil || !retired {
		t.Fatal(retired, err)
	}
	attachBuild(t, f, agent, app, id)
	f.call("POST", path+"/checkout", `{"force":true}`, 200)
	f.call("DELETE", path, "", 200)
}

func composerBody(soul string) string {
	return `{"variant":"agent_app","save_strategy":"save_to_current_version","agent_soul":` + soul + `}`
}

type editorAccess struct {
	rosterAccess
	read, query bool
}

func (a *editorAccess) KnowledgeSpaceAccess(_ context.Context, tenant, account, id string, query bool) (bool, error) {
	if query {
		return a.query, nil
	}
	return a.read, nil
}

func TestAgentRosterBuildSave(t *testing.T) {
	f := setup(t)
	created := f.call("POST", "/agent", `{"name":"Builder"}`, 201)
	agent := created["id"].(string)
	path := "/agent/" + agent + "/build-draft"
	put := func(soul string, want int) map[string]any { return f.call("PUT", path, composerBody(soul), want) }
	f.call("PUT", path, `{"variant":"agent_app"}`, 422)
	f.call("PUT", path, `{"variant":"workflow","save_strategy":"save_as_new_version","agent_soul":{}}`, 400)
	put("null", 400)
	put(`{"allow_temporary_agents":true}`, 400)
	put(`{"prompt":{"system_prompt":"[\u00a7agent:other\u00a7]"}}`, 400)
	tool := func(id string) string {
		return `{"tools":{"dify_tools":[{"provider_type":"api","provider_id":"test","runtime_parameters":{"app":{"app_id":"` + id + `"}}}]}}`
	}
	put(tool(uuid.NewString()), 400)
	f.call("GET", path, "", 404)
	response := put(tool(created["app_id"].(string)), 200)
	draft := response["draft"].(map[string]any)["id"].(string)
	pgtest.Exec(t, f.db, `UPDATE agent_config_drafts SET config_snapshot='{"prompt":{"system_prompt":"stay"},"config_files":[{"file_kind":"tool_file","file_id":"old","name":"log.txt"}],"allow_temporary_agents":true}' WHERE id=$1`, draft)
	saved := put(`{"config_note":"updated","tools":{"cli_tools":[{"name":"echo"}]}}`, 200)
	soul := saved["agent_soul"].(map[string]any)
	cli := soul["tools"].(map[string]any)["cli_tools"].([]any)[0].(map[string]any)
	if saved["draft"].(map[string]any)["id"] != draft || soul["prompt"].(map[string]any)["system_prompt"] != "stay" || len(soul["config_files"].([]any)) != 1 || soul["allow_temporary_agents"] != true || len(cli["id"].(string)) != 12 {
		t.Fatal(saved)
	}
	put(`{"config_files":[],"allow_temporary_agents":false}`, 400)
	if after := f.call("GET", path, "", 200)["agent_soul"].(map[string]any); after["config_note"] != "updated" || len(after["config_files"].([]any)) != 1 {
		t.Fatal(after)
	}
	if after := put(`{"config_files":[]}`, 200)["agent_soul"].(map[string]any); len(after["config_files"].([]any)) != 0 {
		t.Fatal(after)
	}
	put(`{"knowledge":{"sets":[{"id":"local","name":"docs","datasets":[{"id":"8d796332-d7a7-41b0-a221-b8282b684385"}],"query":{"mode":"user_query"},"retrieval":{"mode":"multiple"}}]}}`, 200)
	space := uuid.NewString()
	knowledge := `{"knowledge":{"spaces":[{"id":"side","control_space_id":"` + space + `","name":"test"}]}}`
	put(knowledge, 400)
	pgtest.Exec(t, f.db, `INSERT INTO knowledge_fs_control_spaces(id,tenant_id,knowledge_space_id,knowledge_space_revision,owner_account_id,state,resource_version,provisioning_key)
 VALUES($1,$2,$3,9,$4,'active',20,'space')`, space, f.tenant, uuid.NewString(), f.account)
	access := &editorAccess{}
	f.auth.Enterprise = access
	f.auth.Config.RBACEnabled = true
	access.read = true
	put(knowledge, 400)
	access.query = true
	access.read = false
	put(knowledge, 400)
	access.read = true
	put(knowledge, 200)
	if access.scene != "agent_edit" || access.id != agent {
		t.Fatal(access)
	}
	access.denied = true
	put("{}", 403)
}

func TestAgentRosterBuildApplyPreview(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	owner := f.call("POST", "/agent", `{"name":"Builder"}`, 201)
	agent, app := owner["id"].(string), owner["app_id"].(string)
	sc := domain.Scope{Tenant: f.tenant, Account: f.account, Agent: agent}
	path := "/agent/" + agent
	personal := f.call("POST", path+"/build-draft/checkout", "{}", 200)["draft"].(map[string]any)["id"].(string)
	attachBuild(t, f, agent, app, personal)
	shared := f.call("GET", path+"/composer", "", 200)["draft"].(map[string]any)["id"].(string)
	exec := func(q string, args ...any) { t.Helper(); pgtest.Exec(t, f.db, q, args...) }
	var conversation string
	if err := f.db.QueryRow(ctx, `UPDATE agent_debug_conversations SET draft_type='draft' WHERE agent_id=$1 RETURNING conversation_id::text`, agent).Scan(&conversation); err != nil {
		t.Fatal(err)
	}
	ws, p := uuid.NewString(), uuid.NewString()
	exec(`INSERT INTO agent_workspaces(id,tenant_id,app_id,owner_type,owner_id,owner_scope_key,backend_workspace_ref)
 VALUES($1,$2,$3,'conversation',$4,'root','preview-ws')`, ws, f.tenant, app, conversation)
	exec(`INSERT INTO agent_workspace_bindings(id,tenant_id,app_id,workspace_id,agent_id,agent_config_version_id,agent_config_version_kind,backend_binding_ref)
 VALUES($1,$2,$3,$4,$5,$6,'draft','preview')`, p, f.tenant, app, ws, agent, personal)
	exec(`UPDATE conversations SET agent_workspace_binding_id=$1 WHERE id=$2`, p, conversation)
	src, err := f.store.PrepareBuildApply(ctx, sc)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.store.ApplyBuild(ctx, sc, src, domain.BuildHome{}); err != domain.ErrBuildSandbox {
		t.Fatalf("wrong preview generation: %v", err)
	}
	exec(`UPDATE agent_workspace_bindings SET agent_config_version_id=$1 WHERE id=$2`, shared, p)
	child := uuid.NewString()
	exec(`UPDATE agent_config_drafts SET config_snapshot=$1 WHERE id=$2`, `{"call_agents":[{"agent_id":"`+child+`","kind":"dify"}],"allow_temporary_agents":true}`, shared)
	if _, err = f.store.ApplyBuild(ctx, sc, src, domain.BuildHome{}); err != nil {
		t.Fatal(err)
	}
	current := f.call("GET", path+"/composer", "", 200)["agent_soul"].(map[string]any)
	if current["allow_temporary_agents"] != true || current["call_agents"].([]any)[0].(map[string]any)["agent_id"] != child {
		t.Fatal(current)
	}
	var cleared bool
	if err = f.db.QueryRow(ctx, `SELECT c.agent_workspace_binding_id IS NULL AND b.status='retired' AND w.status='retired'
 FROM conversations c JOIN agent_workspace_bindings b ON b.app_id=c.app_id AND b.id=$1
 JOIN agent_workspaces w ON w.id=b.workspace_id WHERE c.id=$2`, p, conversation).Scan(&cleared); err != nil || !cleared {
		t.Fatal(err, cleared)
	}
}
