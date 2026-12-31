package transport_test

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestAgentRosterConsole(t *testing.T) {
	f := setup(t)
	created := f.call("POST", "/agent", `{"name":"Ada","role":"  编辑  ","description":"proofread","icon_type":"emoji","icon":"📖"}`, 201)
	agent, app := created["id"].(string), created["app_id"].(string)
	if agent == app || created["backing_app_id"] != app || created["access_ready"] != false || created["enable_site"] != false || created["enable_api"] != false || created["role"] != "编辑" || created["debug_conversation_id"] == nil || created["site"] == nil || created["api_base_url"] != "https://api.example.test/v1" {
		t.Fatal(created)
	}
	if _, ok := created["bound_agent_id"]; ok {
		t.Fatal("unexpected bound_agent_id")
	}
	path := "/agent/" + agent
	f.call("GET", "/agent/"+app, "", 404)
	f.call("POST", "/agent", `{"name":"Ada"}`, 409)
	if v := f.call("GET", path, "", 200); v["debug_conversation_id"] != created["debug_conversation_id"] || v["debug_conversation_has_messages"] != false {
		t.Fatal(v)
	}
	f.call("POST", path+"/api-enable", `{"enable_api":true}`, 409)
	updated := f.call("PUT", path, `{"name":"Renamed","icon_type":"emoji","icon":"A","description":"new","max_active_requests":4}`, 200)
	if updated["name"] != "Renamed" || updated["role"] != "编辑" || updated["max_active_requests"] != float64(4) {
		t.Fatal(updated)
	}
	f.call("POST", "/agent", `{"name":"Ada"}`, 201)
	f.call("PUT", path, `{"name":"Ada","role":"bad"}`, 409)
	if v := f.call("GET", path, "", 200); v["name"] != "Renamed" || v["role"] != "编辑" {
		t.Fatal(v)
	}
	var name, status string
	if err := f.db.QueryRow(t.Context(), "SELECT name FROM agents WHERE id=$1", agent).Scan(&name); err != nil || name != "Renamed" {
		t.Fatal(err, name)
	}
	pgtest.Exec(t, f.db, "UPDATE tenant_account_joins SET role='normal' WHERE account_id=$1", f.account)
	f.call("GET", path, "", 200)
	f.call("PUT", path, `{"name":"Bad edit"}`, 403)
	f.call("DELETE", path, "", 403)
	pgtest.Exec(t, f.db, "UPDATE tenant_account_joins SET role='owner' WHERE account_id=$1", f.account)
	f.call("DELETE", path, "", 204)
	f.call("GET", path, "", 404)
	if err := f.db.QueryRow(t.Context(), "SELECT status FROM agents WHERE id=$1", agent).Scan(&status); err != nil || status != "archived" {
		t.Fatal(err, status)
	}
}

type rosterAccess struct {
	creationAccess
	scene, kind, id string
	denied          bool
}

func (a *rosterAccess) CheckAccess(_ context.Context, tenant, account, scene, kind, id string) (bool, error) {
	a.scene, a.kind, a.id = scene, kind, id
	return !a.denied, nil
}
func TestAgentRosterPermissions(t *testing.T) {
	f := setup(t)
	access := &rosterAccess{}
	f.auth.Enterprise = access
	f.auth.Config.RBACEnabled = true
	f.auth.Config.RBACAgentAutoInclude = true
	item := f.call("POST", "/agent", `{"name":"Test"}`, 201)
	agent := item["id"].(string)
	want := commercial.AccessTarget{Tenant: f.tenant, Actor: f.account, Kind: "agent", Resource: agent}
	if access.scene != "agent_create" || access.kind != "" || access.id != "" || access.target != want || !access.automatic {
		t.Fatal(access)
	}
	j, ok, err := f.auth.Sessions.ClaimAccessSync(t.Context())
	if err != nil || !ok || j.Resource != agent || j.Kind != "agent" {
		t.Fatal(j, ok, err)
	}
	access.denied = true
	for method, scene := range map[string]string{"GET": "agent_preview", "PUT": "agent_edit", "DELETE": "agent_delete"} {
		f.call(method, "/agent/"+agent, "", 403)
		if access.scene != scene || access.kind != "agent" || access.id != agent {
			t.Fatal(access)
		}
	}
	f.call("GET", "/agent/"+uuid.NewString(), "", 403)
}

func TestAgentRosterInvites(t *testing.T) {
	f := setup(t)
	exec := func(query string, args ...any) { t.Helper(); pgtest.Exec(t, f.db, query, args...) }
	exec(`INSERT INTO tenant_default_models(tenant_id,provider_name,model_name,model_type) VALUES($1,'openai','demo','llm')`, f.tenant)
	target := f.call("POST", "/agent", `{"name":"Research %","role":"Editor"}`, 201)["id"].(string)
	caller := f.call("POST", "/agent", `{"name":"Writer"}`, 201)
	path := "/agent/invite-options"
	f.call("GET", path+"?tag_ids=bad", "", 422)
	if v := f.call("GET", path, "", 200); v["total"] != float64(0) {
		t.Fatal(v)
	}
	exec(`INSERT INTO agent_config_revisions(id,tenant_id,agent_id,current_snapshot_id,revision,operation)
 SELECT gen_random_uuid(),tenant_id,id,active_config_snapshot_id,2,'publish_draft' FROM agents WHERE id=$1`, target)
	exec("UPDATE agents SET active_config_is_published=true WHERE id=$1", target)
	exec(`INSERT INTO agent_config_drafts(id,tenant_id,agent_id,draft_type,draft_owner_key,config_snapshot) VALUES(gen_random_uuid(),$1,$2,'draft','',$3)`, f.tenant, caller["id"], `{"call_agents":[{"kind":"dify","agent_id":"`+target+`"},{"kind":"dify","agent_id":"`+target+`"}]}`)
	app := f.call("POST", "/apps", `{"mode":"workflow","name":"Uses research"}`, 201)["id"].(string)
	for _, version := range []string{"draft", "historical", "live"} {
		workflow := uuid.NewString()
		exec(`INSERT INTO workflows(id,tenant_id,app_id,type,version,graph,features,created_by,updated_at) VALUES($1,$2,$3,'workflow',$4,'{}','{}',$5,now())`, workflow, f.tenant, app, version, f.account)
		for _, node := range []string{"beta", "alpha"} {
			exec(`INSERT INTO workflow_agent_node_bindings(tenant_id,app_id,workflow_id,node_id,binding_type,agent_id,node_job_config,workflow_version)
 VALUES($1,$2,$3,$4,'roster_agent',$5,'{}',$6)`, f.tenant, app, workflow, node, target, version)
		}
		if version == "live" {
			exec("UPDATE apps SET workflow_id=$1 WHERE id=$2", workflow, app)
		}
	}
	tag := uuid.NewString()
	exec("INSERT INTO tags(id,tenant_id,type,name,created_by) VALUES($1,$2,'agent','Ready',$3)", tag, f.tenant, f.account)
	exec("INSERT INTO tag_bindings(tag_id,tenant_id,target_id,created_by) VALUES($1,$2,$3,$4)", tag, f.tenant, target, f.account)
	if v := f.call("GET", path+"?tag_ids="+tag+"&tag_ids="+uuid.NewString(), "", 200); v["total"] != float64(0) {
		t.Fatal(v)
	}
	got := f.call("GET", path+"?tag_ids="+tag+"&app_id="+app+"&keyword=%25", "", 200)
	if got["total"] != float64(1) {
		t.Fatal(got)
	}
	item := got["data"].([]any)[0].(map[string]any)
	if item["id"] != target || item["in_current_workflow_count"] != float64(2) || item["reference_count"] != float64(2) || item["published_reference_count"] != float64(1) || item["published_node_reference_count"] != float64(2) || len(item["tags"].([]any)) != 1 {
		t.Fatal(item)
	}
	snapshot := item["active_config_snapshot"].(map[string]any)
	if snapshot["agent_id"] != target || snapshot["config_snapshot"] != nil || snapshot["version"] != float64(1) {
		t.Fatal(snapshot)
	}
	refs := f.call("GET", "/agent/"+target+"/referencing-workflows", "", 200)
	if refs["data"].([]any)[0].(map[string]any)["workflow_version"] != "live" || refs["agent_app_references"].([]any)[0].(map[string]any)["agent_id"] != caller["id"] {
		t.Fatal(refs)
	}
	f.call("GET", "/agent?publication_status=other", "", 422)
	roster := f.call("GET", "/agent?publication_status=published&is_created_by_me=true", "", 200)
	counts := roster["publication_counts"].(map[string]any)
	if roster["total"] != float64(1) || counts["published"] != float64(1) || counts["drafts"] != float64(1) || roster["page"] != float64(1) {
		t.Fatal(roster)
	}
	summary := roster["data"].([]any)[0].(map[string]any)
	if summary["id"] != target || summary["debug_conversation_id"] == "" || summary["active_config_is_published"] != true || summary["reference_count"] != float64(2) || len(summary["agent_app_references"].([]any)) != 1 || len(summary["published_references"].([]any)[0].(map[string]any)) != 5 {
		t.Fatal(summary)
	}
	if v := f.call("GET", "/agent?tag_ids="+tag+"&publication_status=drafts", "", 200); v["total"] != float64(0) || v["publication_counts"].(map[string]any)["published"] != float64(1) {
		t.Fatal(v)
	}
	if v := f.call("GET", "/agent?tag_ids="+tag+"&name=%25", "", 200); v["total"] != float64(1) {
		t.Fatal(v)
	}
	if v := f.call("GET", "/agent?limit=1&page=3", "", 200); v["total"] != float64(2) || len(v["data"].([]any)) != 0 {
		t.Fatal(v)
	}
	if v := f.call("GET", "/agent?creator_ids="+uuid.NewString(), "", 200); v["total"] != float64(0) {
		t.Fatal(v)
	}
	if v := f.call("GET", path+"?page=2", "", 200); v["total"] != float64(1) || len(v["data"].([]any)) != 0 {
		t.Fatal(v)
	}
}

func TestAgentRosterCopy(t *testing.T) {
	f := setup(t)
	src := f.call("POST", "/agent", `{"name":"Writer","description":"details","role":"Editor"}`, 201)
	agent, app := src["id"].(string), src["app_id"].(string)
	path := "/agent/" + agent
	pgtest.Exec(t, f.db, `UPDATE apps SET api_rpm=18,max_active_requests=7 WHERE id=$1`, app)
	pgtest.Exec(t, f.db, `UPDATE app_model_configs SET opening_statement='Hello' WHERE app_id=$1`, app)
	frozen, live := uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, f.db, `INSERT INTO agent_skill_bindings(id,tenant_id,agent_id,skill_id,priority) VALUES(gen_random_uuid(),$1,$2,$3,0)`, f.tenant, agent, frozen)
	f.call("PUT", path+"/composer", composerBody(configuredAgent), 200)
	f.call("POST", path+"/publish", `{"version_note":"first version"}`, 200)
	pgtest.Exec(t, f.db, `UPDATE agent_skill_bindings SET skill_id=$1 WHERE agent_id=$2`, live, agent)
	copy := func(body, expectedName, skill string) map[string]any {
		t.Helper()
		out := f.call("POST", path+"/copy", body, 201)
		if out["name"] != expectedName || out["id"] == agent || out["app_id"] == app || out["access_ready"] != false || out["enable_site"] != false || out["enable_api"] != false || out["max_active_requests"] != float64(7) || out["debug_conversation_id"] == nil {
			t.Fatal(out)
		}
		var got, note, model, opening string
		var limit int
		if err := f.db.QueryRow(t.Context(), `SELECT b.skill_id::text,v.version_note,v.config_snapshot::jsonb#>>'{model,model}',m.opening_statement,a.api_rpm FROM agents g JOIN apps a ON g.app_id=a.id JOIN app_model_configs m ON a.app_model_config_id=m.id JOIN agent_skill_bindings b ON b.agent_id=g.id JOIN agent_config_snapshots v ON v.id=g.active_config_snapshot_id WHERE g.id=$1 AND v.version=1 AND NOT g.active_config_is_published`, out["id"]).Scan(&got, &note, &model, &opening, &limit); err != nil || got != skill || note != "first version" || model != "chat" || opening != "Hello" || limit != 18 {
			t.Fatal(got, note, model, opening, limit, err)
		}
		return out
	}
	one := copy("{}", "Writer copy", frozen)
	if one["role"] != "Editor" || one["description"] != "details" {
		t.Fatal(one)
	}
	f.call("PUT", path+"/composer", composerBody(`{"config_note":"unreleased"}`), 200)
	two := copy(`{"description":"","role":"  Reviewer "}`, "Writer copy 2", live)
	if two["description"] != "" || two["role"] != "Reviewer" {
		t.Fatal(two)
	}
	f.call("POST", path+"/copy", `{"name":"Writer"}`, 409)
	f.call("POST", "/agent/"+app+"/copy", "{}", 404)
	pgtest.Exec(t, f.db, `UPDATE tenant_account_joins SET role='normal' WHERE account_id=$1`, f.account)
	f.call("POST", path+"/copy", "{}", 403)
}

func TestAgentBackingAccess(t *testing.T) {
	f := setup(t)
	created := f.call("POST", "/agent", `{"name":"Public"}`, 201)
	public, agent, private := created["app_id"].(string), created["id"].(string), uuid.NewString()
	pgtest.Exec(t, f.db, `INSERT INTO apps(id,tenant_id,name,mode,enable_api,enable_site) VALUES($1,$2,'Private','agent',true,true)`, private, f.tenant)
	pgtest.Exec(t, f.db, `UPDATE agents SET backing_app_id=$2 WHERE id=$1`, agent, private)
	appPath, agentPath := "/apps/"+private, "/agent/"+agent
	check := func() {
		t.Helper()
		f.call("GET", appPath, "", 404)
		f.call("GET", appPath+"/trace", "", 404)
		f.call("GET", appPath+"/api-keys", "", 404)
		f.call("POST", appPath+"/site-enable", `{"enable_site":false}`, 404)
		f.call("PUT", appPath, `{"name":"changed"}`, 404)
		f.call("DELETE", appPath, "", 404)
		var ok bool
		if err := f.db.QueryRow(t.Context(), `SELECT name='Private' AND enable_site FROM apps WHERE id=$1`, private).Scan(&ok); err != nil || !ok {
			t.Fatal("private app mutated", err)
		}
	}
	check()
	f.call("GET", "/apps/"+public+"/trace", "", 200)
	f.call("GET", agentPath+"/trace", "", 200)
	f.call("GET", agentPath+"/log-exports/latest", "", 200)
	detail := f.call("GET", agentPath, "", 200)
	if detail["backing_app_id"] != private || detail["app_id"] != public || detail["hidden_app_backed"] != true {
		t.Fatal("incorrect Agent identity")
	}
	pgtest.Exec(t, f.db, "UPDATE agents SET status='archived',app_id=NULL WHERE id=$1", agent)
	check()
	f.call("GET", agentPath, "", 404)
}

func TestAgentSiteToggle(t *testing.T) {
	f := setup(t)
	doc := f.call("POST", "/agent", `{"name":"Toggle"}`, 201)
	agent, app := doc["id"].(string), doc["backing_app_id"].(string)
	pgtest.Exec(t, f.db, `INSERT INTO agent_config_revisions(id,tenant_id,agent_id,current_snapshot_id,revision,operation)
 SELECT gen_random_uuid(),tenant_id,id,active_config_snapshot_id,2,'publish_draft' FROM agents WHERE id=$1`, agent)
	pgtest.Exec(t, f.db, "UPDATE agents SET active_config_is_published=true WHERE id=$1", agent)
	for _, enabled := range []bool{true, false, true} {
		body := `{"enable_site":false}`
		if enabled {
			body = `{"enable_site":true}`
		}
		changed := f.call("POST", "/apps/"+app+"/site-enable", body, 200)
		if changed["id"] != app || changed["enable_site"] != enabled || changed["mode"] != "agent" {
			t.Fatalf("unexpected toggle response: %v", changed)
		}
		if got := f.call("GET", "/agent/"+agent, "", 200); got["enable_site"] != enabled {
			t.Fatal("toggle did not persist")
		}
	}
	if f.call("GET", "/apps", "", 200)["total"] != float64(0) {
		t.Fatal("roster Agent leaked into regular apps")
	}
}
