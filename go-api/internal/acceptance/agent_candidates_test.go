package acceptance_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestAgentComposerCandidates(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, toolCatalogDaemon(t))
	d.start("api")
	d.Login()
	exec := func(q string, args ...any) { t.Helper(); pgtest.Exec(t, db, q, args...) }
	agent := d.JSON("POST", "agent", object{"name": "Editor"}, 201)["id"].(string)
	missing := uuid.NewString()
	raw := `{"knowledge":{"sets":[{"id":"s","name":"docs","query":{"mode":"generated_query"},"retrieval":{"mode":"multiple"},"datasets":[{"id":"` + missing + `","name":"retained"}]}]},"tools":{"cli_tools":[{"name":"off","enabled":false},{"name":"on","enabled":true}]}}`
	exec(`INSERT INTO agent_config_drafts(id,tenant_id,agent_id,draft_type,draft_owner_key,config_snapshot) VALUES(gen_random_uuid(),$1,$2,'draft','',$3)`, d.Tenant, agent, raw)
	get := func(path string) object { t.Helper(); return d.JSON("GET", path+"/candidates", nil, 200) }
	v := get("agent/" + agent + "/composer")
	allowed := v["allowed_soul_candidates"].(object)
	if v["variant"] != "agent_app" || v["truncated"] != false || len(allowed["cli_tools"].([]any)) != 1 {
		t.Fatal(v)
	}
	sets := allowed["knowledge_sets"].([]any)
	if len(sets) != 1 || sets[0].(object)["missing_dataset_ids"].([]any)[0] != missing {
		t.Fatal(sets)
	}
	choices, _ := json.Marshal(allowed["dify_tools"])
	if !strings.Contains(string(choices), "langgenius/demo/public/*") || !strings.Contains(string(choices), "time/*") || strings.Contains(string(choices), "credentials") {
		t.Fatalf("unexpected provider projection: %s", choices)
	}
	app := d.JSON("POST", "apps", object{"name": "Builder", "mode": "workflow"}, 201)["id"].(string)
	path := "apps/" + app + "/workflows/draft/nodes/target/agent-composer"
	empty := get(path)
	if empty["variant"] != "workflow" || len(empty["allowed_node_job_candidates"].(object)["previous_node_outputs"].([]any)) != 0 {
		t.Fatal(empty)
	}
	workflow := uuid.NewString()
	exec(`INSERT INTO workflows(id,tenant_id,app_id,type,version,graph,features,created_by,updated_at)
 VALUES($1,$2,$3,'workflow','draft',$4,'{}',$5,now())`, workflow, d.Tenant, app, `{"nodes":[
 {"id":"a","data":{"type":"start","title":"Inputs","variables":[{"variable":"topic","type":"text-input"}]}},
 {"id":"b","data":{"type":"agent","version":"2","agent_node_kind":"dify_agent"}},
 {"id":"other","data":{"type":"llm"}},
 {"id":"c","data":{"type":"code"}},
 {"id":"target","data":{"type":"agent","version":"2","agent_node_kind":"dify_agent"}}],
 "edges":[{"source":"a","target":"b"},{"source":"b","target":"target"},{"source":"target","target":"b"},{"source":"c","target":"target"}]}`, d.Account)
	exec(`INSERT INTO workflow_agent_node_bindings(tenant_id,app_id,workflow_id,node_id,binding_type,agent_id,node_job_config,workflow_version)
 VALUES($1,$2,$3,'b','roster_agent',$4,'{"declared_outputs":[{"name":"result","type":"number"}],"output_routes":{"enabled":true,"routes":[{"id":"left","name":"A"},{"id":"right","name":"B"}]}}','draft')`, d.Tenant, app, workflow, agent)
	variable := func(account, node, name string) {
		exec(`INSERT INTO workflow_draft_variables(app_id,user_id,node_id,name,description,selector,value_type,value,visible,editable)
 VALUES($1,$2,$3,$4,'','[]','string','private value',true,false)`, app, account, node, name)
	}
	variable(d.Account, "sys", "app_id")
	variable(d.Account, "other", "unrelated")
	variable(d.Account, "b", "ignored")
	variable(d.Account, "c", "answer")
	variable(d.Account, "target", "cycle")
	variable(uuid.NewString(), "c", "other_user")
	read := func() []any {
		return get(path)["allowed_node_job_candidates"].(object)["previous_node_outputs"].([]any)
	}
	outputs := read()
	expected := []string{"System/app_id", "Inputs/topic", "b/text", "b/switch", "b/result", "c/answer"}
	if len(outputs) != len(expected) {
		t.Fatal(outputs)
	}
	for i, want := range expected {
		if outputs[i].(object)["name"] != want {
			t.Fatal(outputs)
		}
	}
	exec(`UPDATE workflow_agent_node_bindings SET node_job_config='broken' WHERE workflow_id=$1`, workflow)
	if got := read(); len(got) != 4 || got[2].(object)["name"] != "b/ignored" {
		t.Fatal(got)
	}
}
