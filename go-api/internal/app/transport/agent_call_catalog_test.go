package transport_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

type catalogAccess struct {
	rosterAccess
	ids []string
}

func (c *catalogAccess) AgentWhitelist(context.Context, string, string) (commercial.Whitelist, error) {
	return commercial.Whitelist{IDs: c.ids}, nil
}
func (c *catalogAccess) Permissions(context.Context, string, string, commercial.Resources) (commercial.Permissions, error) {
	return commercial.Permissions{}, nil
}

func TestAgentRosterCallCatalog(t *testing.T) {
	f := setup(t)
	exec := func(s string, args ...any) { t.Helper(); pgtest.Exec(t, f.db, s, args...) }
	create := func(name string) string {
		t.Helper()
		agent := f.call("POST", "/agent", `{"name":"`+name+`"}`, 201)["id"].(string)
		f.call("PUT", "/agent/"+agent+"/composer", composerBody(configuredAgent), 200)
		f.call("POST", "/agent/"+agent+"/publish", "{}", 200)
		return agent
	}
	parent, a, b := create("Parent"), create("Alpha%"), create("beta")
	child := f.call("POST", "/agent", `{"name":"Unpublished"}`, 201)["id"].(string)
	id := uuid.NewString()
	exec(`UPDATE agent_config_snapshots SET config_snapshot=$2,summary='Published' WHERE id=(SELECT active_config_snapshot_id FROM agents WHERE id=$1)`, a,
		`{"config_note":"private","config_skills":[{"name":"helper","description":"a helper","file_id":"`+id+`"},{"name":"missing","is_missing":true}],"app_variables":[{"name":"document","type":"file","required":true},{"name":"param","type":"text","default":"secret"}]}`)
	exec(`INSERT INTO agent_skill_binding_snapshots(id,tenant_id,agent_id,config_snapshot_id,skill_id,priority)
 SELECT gen_random_uuid(),tenant_id,id,active_config_snapshot_id,$2,1 FROM agents WHERE id=$1`, a, id)
	saved := `{"call_agents":[{"kind":"dify","agent_id":"` + a + `"},{"kind":"dify","agent_id":"` + child + `"},{"kind":"dify","agent_id":"` + uuid.NewString() + `"}]}`
	exec(`UPDATE agent_config_drafts SET config_snapshot=$1 WHERE agent_id=$2`, saved, parent)
	root := "/agent/" + parent + "/composer/call-agents"
	items := func(url string) []any { t.Helper(); return f.call("GET", url, "", 200)["items"].([]any) }
	first := f.call("GET", root+"?limit=1", "", 200)
	if first["has_more"] != true || first["can_connect_external"] != false || first["items"].([]any)[0].(map[string]any)["name"] != "Alpha%" {
		t.Fatal(first)
	}
	if v := items(root + "?page=2&limit=1"); len(v) != 1 || v[0].(map[string]any)["name"] != "beta" {
		t.Fatal(v)
	}
	if v := items(root + "?keyword=%25&kind=dify"); len(v) != 1 {
		t.Fatal(v)
	}
	f.call("GET", root+"?limit=101", "", 422)
	refs := items(root + "/references")
	for i, want := range []string{"available", "unpublished", "deleted"} {
		if refs[i].(map[string]any)["state"] != want {
			t.Fatal(refs)
		}
	}
	card := func(base, target string, want int) map[string]any {
		t.Helper()
		return f.call("GET", base+"/dify/"+target+"/card", "", want)
	}
	card(root, child, 404)
	card(root, parent, 404)
	visible := card(root, a, 200)
	data, _ := json.Marshal(visible)
	info := visible["card"].(map[string]any)
	if visible["can_edit"] != true || info["description"] != "Published" || info["version"] != "2" || len(info["input_modes"].([]any)) != 2 || len(info["skills"].([]any)) != 2 || info["skills"].([]any)[1].(map[string]any)["id"] != id {
		t.Fatal(visible)
	}
	for _, secret := range []string{"private", "secret", "file_id", "missing", "config_note"} {
		if strings.Contains(string(data), secret) {
			t.Fatalf("leaked %s in %s", secret, data)
		}
	}
	f.auth.Enterprise = &catalogAccess{ids: []string{parent, b}}
	f.auth.Config.RBACEnabled = true
	if v := items(root); len(v) != 1 || v[0].(map[string]any)["name"] != "beta" {
		t.Fatal(v)
	}
	for _, v := range items(root + "/references") {
		item := v.(map[string]any)
		if item["state"] != "forbidden" || item["name"] != nil || item["version_id"] != nil {
			t.Fatal(item)
		}
	}
	card(root, a, 404)
}

func TestAgentRosterNodeCallCatalog(t *testing.T) {
	f := setup(t)
	exec := func(s string, args ...any) { t.Helper(); pgtest.Exec(t, f.db, s, args...) }
	parent := f.call("POST", "/agent", `{"name":"Published"}`, 201)["id"].(string)
	root := "/agent/" + parent
	f.call("PUT", root+"/composer", composerBody(configuredAgent), 200)
	active := f.call("POST", root+"/publish", "{}", 200)["active_config_snapshot_id"].(string)
	app := f.call("POST", "/apps", `{"mode":"workflow","name":"Workflow"}`, 201)["id"].(string)
	workflow, inline, old, newer := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec(`INSERT INTO workflows(id,tenant_id,app_id,type,version,graph,features,created_by,updated_at)
 VALUES($1,$2,$3,'workflow','draft','{}','{}',$4,now())`, workflow, f.tenant, app, f.account)
	exec(`INSERT INTO agents(id,tenant_id,app_id,workflow_id,workflow_node_id,scope,source,name,role,description,active_config_snapshot_id)
 VALUES ($1,$2,$3,$4,'inline','workflow_only','workflow_node','Local','worker','',$5)`, inline, f.tenant, app, workflow, newer)
	exec(`INSERT INTO agent_config_snapshots(id,tenant_id,agent_id,version,config_snapshot) VALUES($1,$2,$3,1,$4),($5,$2,$3,2,'{}')`,
		old, f.tenant, inline, `{"call_agents":[{"kind":"dify","agent_id":"`+parent+`"}]}`, newer)
	exec(`INSERT INTO workflow_agent_node_bindings(tenant_id,app_id,workflow_id,node_id,binding_type,agent_id,current_snapshot_id,node_job_config,workflow_version)
 VALUES($1,$2,$3,'inline','inline_agent',$4,$5,'{}','draft'),($1,$2,$3,'shared','roster_agent',$6,NULL,'{}','draft')`, f.tenant, app, workflow, inline, old, parent)
	path := func(node string) string {
		return "/apps/" + app + "/workflows/draft/nodes/" + node + "/agent-composer/call-agents"
	}
	refs := func(node string) []any {
		t.Helper()
		return f.call("GET", path(node)+"/references", "", 200)["items"].([]any)
	}
	if r := refs("inline"); len(r) != 1 || r[0].(map[string]any)["version_id"] != active {
		t.Fatal(r)
	}
	if r := refs("shared"); len(r) != 0 {
		t.Fatal(r)
	}
	if r := refs("empty"); len(r) != 0 {
		t.Fatal(r)
	}
	if v := f.call("GET", path("shared"), "", 200); len(v["items"].([]any)) != 0 {
		t.Fatal(v)
	}
	if v := f.call("GET", path("inline")+"/dify/"+parent+"/card", "", 200); v["card"].(map[string]any)["version_id"] != active {
		t.Fatal(v)
	}
	f.call("GET", path("shared")+"/dify/"+parent+"/card", "", 404)
	exec(`UPDATE agents SET workflow_node_id='other' WHERE id=$1`, inline)
	f.call("GET", path("inline")+"/references", "", 404)
}

func TestExternalCallCatalog(t *testing.T) {
	f := setup(t)
	parent := f.call("POST", "/agent", `{"name":"Parent"}`, 201)["id"].(string)
	id := externalFixture(f, "Weather", true)
	disabled := externalFixture(f, "Unavailable", false)
	editor := "/agent/" + parent + "/composer"
	base := editor + "/call-agents"
	list := func() map[string]any { return f.call("GET", base+"?kind=external", "", 200) }
	if page := list(); len(page["items"].([]any)) != 0 || page["can_connect_external"] != false {
		t.Fatal(page)
	}
	f.auth.Config.ExternalAgents.Enabled = true
	page := list()
	if len(page["items"].([]any)) != 1 || page["can_connect_external"] != true {
		t.Fatal(page)
	}
	item := page["items"].([]any)[0].(map[string]any)
	if target := item["target"].(map[string]any); target["kind"] != "external" || target["id"] != id {
		t.Fatal(item)
	}
	card := func(status int) map[string]any { return f.call("GET", base+"/external/"+id+"/card", "", status) }
	f.call("GET", base+"/dify/"+id+"/card", "", 404)
	f.call("GET", base+"/external/"+disabled+"/card", "", 404)
	doc := card(200)
	data := doc["card"].(map[string]any)
	if doc["can_edit"] != true || data["description"] != "Provider name: remote" || data["version_id"] != item["version_id"] || len(data["skills"].([]any)) != 0 || strings.Contains(externalJSON(doc), "sensitive") || strings.Contains(externalJSON(doc), "example.org") {
		t.Fatal(doc)
	}
	add := `{"variant":"agent_app","save_strategy":"add_call_agent","candidate_agent_id":"` + id + `","candidate_kind":"external","expected_config_revision":"0","idempotency_key":"add"}`
	f.call("PUT", editor, strings.Replace(add, id, disabled, 1), 400)
	f.call("PUT", editor, strings.Replace(add, "external", "dify", 1), 400)
	first := f.call("PUT", editor, add, 200)
	replay := f.call("PUT", editor, add, 200)
	refs := replay["agent_soul"].(map[string]any)["call_agents"].([]any)
	if len(refs) != 1 || refs[0].(map[string]any)["kind"] != "external" || first["config_revision"] != replay["config_revision"] {
		t.Fatal(first, replay)
	}
	state := func() any {
		return f.call("GET", base+"/references", "", 200)["items"].([]any)[0].(map[string]any)["state"]
	}
	if v := state(); v != "available" {
		t.Fatal(v)
	}
	pgtest.Exec(t, f.db, "UPDATE tenant_account_joins SET role='editor' WHERE tenant_id=$1", f.tenant)
	if list()["can_connect_external"] != false || card(200)["can_edit"] != false {
		t.Fatal("delegation granted management rights")
	}
	pgtest.Exec(t, f.db, "UPDATE external_agent_heads SET enabled=false WHERE agent_id=$1", id)
	if v := state(); v != "disabled" {
		t.Fatal(v)
	}
	card(404)
	f.auth.Config.ExternalAgents.Enabled = false
	if v := state(); v != "forbidden" {
		t.Fatal(v)
	}
}
