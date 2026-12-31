package transport_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestWorkflowCallChecklist(t *testing.T) {
	f := setup(t)
	app, w, editor := nodeEditor(t, f)
	base := "/apps/" + app + "/workflows/"
	checks := func(status string) []any {
		t.Helper()
		out := f.call("GET", base+"draft/call-agent-checklist", "", 200)
		if out["status"] != status {
			t.Fatal(out)
		}
		return out["findings"].([]any)
	}
	if len(checks("valid")) != 0 {
		t.Fatal("unexpected finding")
	}
	callee := f.call("POST", "/agent", `{"name":"Reference"}`, 201)["id"].(string)
	root := "/agent/" + callee
	f.call("PUT", root+"/composer", composerBody(configuredAgent), 200)
	f.call("POST", root+"/publish", "{}", 200)
	soul := strings.TrimSuffix(configuredAgent, "}") + `,"call_agents":[{"kind":"dify","agent_id":"` + callee + `"}]}`
	before := f.call("PUT", editor, `{"variant":"workflow","save_strategy":"node_job_only","expected_config_revision":"0","agent_soul":`+soul+`}`, 200)
	snapshot := before["active_config_snapshot"].(map[string]any)["id"].(string)
	if len(checks("valid")) != 0 {
		t.Fatal("valid target rejected")
	}
	f.call("POST", base+"publish", "{}", 200)
	active := f.call("GET", base+"publish", "", 200)["id"]
	exec := func(query string, params ...any) { t.Helper(); pgtest.Exec(t, f.db, query, params...) }
	exec("UPDATE agents SET status='archived' WHERE id=$1", callee)
	findings := checks("invalid")
	first := findings[0].(map[string]any)
	if len(findings) != 1 || first["reason"] != "deleted" || first["node_id"] != "writer" || first["node_title"] != "Writer" || first["source_snapshot_id"] != snapshot || first["reference"].(map[string]any)["id"] != callee || first["fix"].(map[string]any)["kind"] != "workflow_node" {
		t.Fatal(first)
	}
	if after := f.call("GET", editor, "", 200); after["config_revision"] != before["config_revision"] {
		t.Fatal("check changed the revision")
	}
	out := f.call("POST", base+"publish", "{}", 400)
	if out["details"].(map[string]any)["reason"] != "invalid_call_agent_references" {
		t.Fatal(out)
	}
	exec("UPDATE agents SET status='active' WHERE id=$1", callee)
	exec(`UPDATE agent_config_snapshots SET config_snapshot='{"model":{"name":"chat","provider":"test"}}' WHERE id=$1`, snapshot)
	if got := checks("incomplete")[0].(map[string]any); got["fix"].(map[string]any)["kind"] != "retry" {
		t.Fatal(got)
	}
	retry := f.call("POST", base+"publish", "{}", 503)
	if retry["details"].(map[string]any)["retryable"] != true {
		t.Fatal(retry)
	}
	var n int
	if err := f.db.QueryRow(t.Context(), "SELECT count(*) FROM workflows WHERE app_id=$1 AND version<>'draft'", app).Scan(&n); err != nil || n != 1 || f.call("GET", base+"publish", "", 200)["id"] != active {
		t.Fatal(n, err)
	}
	exec("UPDATE workflow_agent_node_bindings SET binding_type='roster_agent',agent_id=$2,current_snapshot_id=NULL WHERE workflow_id=$1", w, callee)
	checks("valid")
	exec("UPDATE agents SET status='archived' WHERE id=$1", callee)
	if got := checks("invalid")[0].(map[string]any); got["source_agent_name"] != nil || got["reference"] != nil || got["fix"].(map[string]any)["kind"] != "workflow_node" {
		t.Fatal(got)
	}
}

// spec: agent-v2-workflow-execution/save-other-nodes-around-an-unavailable-reference
func TestWorkflowDraftRetainsUnavailableAgent(t *testing.T) {
	f := setup(t)
	app := f.call("POST", "/apps", `{"mode":"workflow","name":"Roster flow"}`, 201)["id"].(string)
	base := "/apps/" + app + "/workflows/"
	create := func(name string) string {
		t.Helper()
		id := f.call("POST", "/agent", `{"name":"`+name+`"}`, 201)["id"].(string)
		root := "/agent/" + id
		soul := strings.TrimSuffix(configuredAgent, "}") + `,"prompt":{"system_prompt":"Published ` + name + `"}}`
		f.call("PUT", root+"/composer", composerBody(soul), 200)
		f.call("POST", root+"/publish", "{}", 200)
		return id
	}
	old, replacement := create("Original"), create("Replacement")
	type object = map[string]any
	node := func(id, agent string) object {
		return object{"id": id, "data": object{"title": "Task " + id, "type": "agent", "version": "2", "agent_node_kind": "dify_agent", "agent_task": "Process " + id,
			"agent_binding": object{"binding_type": "roster_agent", "agent_id": agent}}}
	}
	save := func(graph object, hash any) any {
		t.Helper()
		data, err := json.Marshal(object{"graph": graph, "features": object{}, "hash": hash})
		if err != nil {
			t.Fatal(err)
		}
		return f.call("POST", base+"draft", string(data), 200)["hash"]
	}
	compose := func(id string) object { return f.call("GET", base+"draft/nodes/"+id+"/agent-composer", "", 200) }
	start := object{"id": "s", "data": object{"type": "start"}}
	graph := object{"nodes": []any{start, node("A", old), node("B", old)}, "edges": []any{object{"source": "s", "target": "A"}, object{"source": "A", "target": "B"}}}
	hash := save(graph, nil)
	previous := compose("A")["active_config_snapshot"].(object)["id"].(string)
	replacementSnapshot := ""
	for _, tc := range []struct{ reason, update string }{
		{"deleted", "UPDATE agents SET status='archived' WHERE id=$1"},
		{"unpublished", "UPDATE agents SET status='active',active_config_snapshot_id=NULL WHERE id=$1"},
	} {
		pgtest.Exec(t, f.db, tc.update, old)
		graph["nodes"] = []any{start, node("A", old), node("B", replacement), node("C", replacement)}
		graph["edges"] = []any{object{"source": "s", "target": "A"}, object{"source": "A", "target": "B"}, object{"source": "B", "target": "C"}}
		hash = save(graph, hash)
		draft := f.call("GET", base+"draft", "", 200)
		if draft["hash"] != hash {
			t.Fatal("read changed workflow hash")
		}
		reopened := draft["graph"].(object)
		nodes := reopened["nodes"].([]any)
		data := nodes[1].(object)["data"].(object)
		binding := data["agent_binding"].(object)
		if binding["is_unavailable"] != true || binding["agent_id"] != old || data["agent_task"] != "Process A" {
			t.Error(tc.reason, data)
		}
		broken := compose("A")
		if broken["agent"] != nil || broken["active_config_snapshot"] != nil || broken["node_job"].(object)["workflow_prompt"] != "Process A" {
			t.Error(tc.reason, "unavailable composer")
		}
		f.call("GET", base+"draft/nodes/A/agent-composer?snapshot_id="+previous, "", 404)
		for i, id := range []string{"B", "C"} {
			config := compose(id)
			snapshot := config["active_config_snapshot"].(object)["id"].(string)
			if replacementSnapshot == "" {
				replacementSnapshot = snapshot
			}
			b := nodes[i+2].(object)["data"].(object)["agent_binding"].(object)
			if b["agent_id"] != replacement || b["is_unavailable"] != nil || b["current_snapshot_id"] != replacementSnapshot ||
				snapshot != replacementSnapshot || config["agent_soul"].(object)["prompt"].(object)["system_prompt"] != "Published Replacement" {
				t.Error(id, b)
			}
		}
		hash = save(reopened, hash)
		var raw string
		if err := f.db.QueryRow(t.Context(), "SELECT graph FROM workflows WHERE id=$1", draft["id"]).Scan(&raw); err != nil || strings.Contains(raw, "is_unavailable") {
			t.Fatal("saved transient availability", err)
		}
		check := f.call("GET", base+"draft/call-agent-checklist", "", 200)
		items := check["findings"].([]any)
		if check["status"] != "invalid" || len(items) != 1 || items[0].(object)["node_id"] != "A" || items[0].(object)["node_title"] != "Task A" || items[0].(object)["reason"] != tc.reason {
			t.Fatal(check)
		}
		if out := f.call("POST", base+"publish", "{}", 400); !strings.Contains(out["message"].(string), "node A references an unavailable") {
			t.Fatal(out)
		}
	}
	graph["nodes"].([]any)[1] = node("A", replacement)
	save(graph, hash)
	f.call("POST", base+"publish", "{}", 200)
	before := f.call("GET", base+"publish", "", 200)
	pgtest.Exec(t, f.db, "UPDATE agents SET status='archived' WHERE id=$1", replacement)
	after := f.call("GET", base+"publish", "", 200)
	if before["id"] != after["id"] || before["hash"] != after["hash"] || !reflect.DeepEqual(before["graph"], after["graph"]) {
		t.Fatal("draft availability changed the published graph")
	}
}
