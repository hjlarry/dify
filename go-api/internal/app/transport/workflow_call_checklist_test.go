package transport_test

import (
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
