package acceptance_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

func agentEditorSave(soul any) object {
	return object{"variant": "agent_app", "save_strategy": "save_to_current_version", "agent_soul": soul}
}

// spec: agent-v2-composer/repair-a-draft-with-a-missing-operation
func TestAgentComposerValidation(t *testing.T) {
	db := pgtest.Open(t)
	var lookups atomic.Int32
	daemon := mock.New(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		if c.Path == "management/tool" {
			lookups.Add(1)
			http.Error(w, "internal provider failure", http.StatusServiceUnavailable)
			return
		}
		if !mock.Model(w, c) {
			t.Error(c.Path)
			http.NotFound(w, r)
		}
	})
	d := isolated(t, db, daemon)
	d.start("api")
	d.Login()
	agent := d.JSON("POST", "agent", object{"name": "Editor"}, 201)["id"].(string)
	path := "agent/" + agent + "/composer"
	validate := func(soul any, want int) object {
		t.Helper()
		return d.JSON("POST", path+"/validate", agentEditorSave(soul), want)
	}
	if got := validate(object{}, 200); got["result"] != "success" || got["tool_issues"] != nil || len(got["warnings"].([]any)) != 0 {
		t.Fatal(got)
	}
	missing := json.RawMessage(`{"knowledge":{"sets":[{"id":"local","name":"docs","datasets":[{"id":"8d796332-d7a7-41b0-a221-b8282b684385"}],"query":{"mode":"generated_query"},"retrieval":{"mode":"multiple","top_k":2}}]}}`)
	if v := validate(missing, 400); v["code"] != "invalid_composer_config_error" || !strings.Contains(v["message"].(string), "knowledge_dataset_not_found") {
		t.Fatal(v)
	}
	target := uuid.NewString()
	pgtest.Exec(t, db, `INSERT INTO tool_api_providers(id,tenant_id,user_id,name,schema,schema_type_str,tools_str,icon,credentials_str,description,custom_disclaimer)
 VALUES($1,$2,$3,'example','{}','openapi',$4,'{}','unreadable','test','')`, target, d.Tenant, d.Account, `[
 {"operation_id":"find","parameters":[{"name":"q","type":"string","form":"form","required":true}]},
 {"operation_id":"dynamic","parameters":[{"name":"city","type":"dynamic-select","form":"form"}]}]`)
	tool := func(name string, params object) object {
		t := object{"provider_type": "api", "provider_id": target}
		if name != "" {
			t["tool_name"] = name
		}
		if params != nil {
			t["runtime_parameters"] = params
		}
		return t
	}
	check := func(tools ...object) object {
		t.Helper()
		return validate(object{"tools": object{"dify_tools": tools}}, 200)
	}
	issue := func(result object, code string) object {
		t.Helper()
		problems, ok := result["tool_issues"].([]any)
		if !ok || len(problems) != 1 || problems[0].(object)["code"] != code {
			t.Fatal(result)
		}
		return problems[0].(object)
	}
	private := object{"tools": object{"dify_tools": []object{tool("find", object{"api_key": "private-marker"})}}}
	if denied := d.JSON("PUT", path, agentEditorSave(private), 400); denied["code"] != "plaintext_secret_not_allowed_error" || strings.Contains(denied["message"].(string), "private-marker") {
		t.Fatal(denied)
	}
	v := check(tool("find", nil))
	if problem := issue(v, "agent_tool_runtime_parameter_missing"); problem["parameter"] != "q" || v["result"] != "invalid" || problem["retryable"] != false {
		t.Fatal(v)
	}
	good := tool("find", object{"q": "docs"})
	if v = check(tool("", nil), good); v["result"] != "success" || v["tool_issues"] != nil {
		t.Fatal(v)
	}
	issue(check(good, good), "agent_tool_name_duplicated")
	issue(check(tool("gone", nil)), "agent_tool_action_not_found")
	issue(check(object{"provider_type": "api", "provider_id": uuid.NewString()}), "agent_tool_declaration_not_found")
	v = check(tool("dynamic", object{"city": "Rome"}))
	if problem := issue(v, "agent_tool_options_pending"); problem["severity"] != "warning" || v["result"] != "success" || problem["retryable"] != true {
		t.Fatal(v)
	}
	plugin := func(op string) object {
		return object{"provider_type": "plugin", "provider_id": "example/tools/search", "tool_name": op, "credential_type": "unauthorized"}
	}
	v = check(plugin("one"), plugin("two"))
	if v["result"] != "invalid" || len(v["errors"].([]any)) != 2 || v["errors"].([]any)[0] != "agent_tool_catalog_unavailable" || lookups.Load() != 1 {
		t.Fatal(v, lookups.Load())
	}
	if after := d.JSON("GET", path, nil, 200); after["draft"] != nil || after["config_revision"] != "0" {
		t.Fatal(after)
	}
	soul := object{"model": object{"model_provider": "provider", "model": "chat", "plugin_id": "plugin"}}
	d.JSON("PUT", path, agentEditorSave(soul), 200)
	publication := d.JSON("POST", "agent/"+agent+"/publish", object{}, 200)["active_config_snapshot_id"]
	soul["tools"] = object{"dify_tools": []object{tool("gone", object{"setting": "private-marker"})}}
	saved := d.JSON("PUT", path, agentEditorSave(soul), 200)["draft"].(object)
	problem := issue(validate(soul, 200), "agent_tool_action_not_found")
	if problem["tool_name"] != "gone" || problem["provider_id"] != target || problem["retryable"] != false {
		t.Fatal(problem)
	}
	reply := d.JSON("POST", "agent/"+agent+"/publish", object{}, 400)
	raw, _ := json.Marshal(reply)
	if reply["code"] != "invalid_composer_config_error" || !strings.Contains(string(raw), "agent_tool_action_not_found") || strings.Contains(string(raw), "private-marker") {
		t.Fatal(reply)
	}
	var kept bool
	if err := db.QueryRow(t.Context(), `SELECT EXISTS(SELECT FROM agents a JOIN agent_config_drafts d ON d.agent_id=a.id WHERE a.id=$1 AND a.active_config_snapshot_id=$2 AND d.id=$3 AND d.config_snapshot::jsonb#>>'{tools,dify_tools,0,tool_name}'='gone')`, agent, publication, saved["id"]).Scan(&kept); err != nil || !kept {
		t.Fatal("draft or published version lost", err)
	}
	soul["tools"] = object{"dify_tools": []object{good}}
	d.JSON("PUT", path, agentEditorSave(soul), 200)
	if repaired := validate(soul, 200); repaired["result"] != "success" {
		t.Fatal(repaired)
	}
}

func TestAgentComposerPublication(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.start("api")
	d.Login()
	create := func(name string) string {
		t.Helper()
		id := d.JSON("POST", "agent", object{"name": name}, 201)["id"].(string)
		d.JSON("PUT", "agent/"+id+"/composer", agentEditorSave(object{"model": object{"model_provider": "provider", "model": "chat", "plugin_id": "plugin"}}), 200)
		return "agent/" + id
	}
	child, parent := create("Callee"), create("Owner")
	childID := strings.TrimPrefix(child, "agent/")
	pub := d.JSON("POST", child+"/publish", object{"version_note": "first version"}, 200)
	if pub["publication_kind"] != "first" || pub["active_config_snapshot"].(object)["version_note"] != "first version" {
		t.Fatal(pub)
	}
	read := d.JSON("GET", parent+"/composer", nil, 200)
	saved := d.JSON("PUT", parent+"/composer", object{"variant": "agent_app", "save_strategy": "add_call_agent", "candidate_agent_id": childID,
		"candidate_kind": "dify", "expected_config_revision": read["config_revision"], "idempotency_key": "bind-child"}, 200)
	setModel := func(value bool) {
		pgtest.Exec(t, db, "UPDATE agents SET active_config_has_model=$2 WHERE id=$1", childID, value)
	}
	setModel(false)
	rejected := d.JSON("POST", parent+"/publish", object{}, 400)
	details := rejected["details"].(object)
	item := details["findings"].([]any)[0].(object)
	if details["retryable"] != false || item["reason"] != "unpublished" || item["reference"].(object)["id"] != childID || item["fix"].(object)["kind"] != "agent_config" {
		t.Fatal(rejected)
	}
	if versions := d.JSON("GET", parent+"/versions", nil, 200); len(versions["data"].([]any)) != 0 {
		t.Fatal(versions)
	}
	setModel(true)
	good := d.JSON("POST", parent+"/publish", object{"version_note": "parent v1"}, 200)
	id := good["active_config_snapshot_id"].(string)
	v := d.JSON("GET", parent+"/versions/"+id, nil, 200)
	if v["display_version"] != float64(1) || v["snapshot_version"] != float64(2) || v["config_snapshot"].(object)["call_agents"].([]any)[0].(object)["agent_id"] != childID {
		t.Fatal(v)
	}
	if current := d.JSON("GET", parent+"/composer", nil, 200); current["config_revision"] != saved["config_revision"] || current["draft"].(object)["base_snapshot_id"] != id {
		t.Fatal(current)
	}
}
