package transport_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func externalCanvas(id, epoch string) string {
	return fmt.Sprintf(`{"nodes":[{"id":"start","data":{"type":"start"}},{"id":"task","data":{"type":"agent","version":"2","title":"Agent","agent_node_kind":"external_a2a","agent_task":"hello","agent_binding":{"binding_type":"roster_agent","agent_id":%q,"binding_epoch":%q},"external_wait":{"enabled":true,"wait_seconds":60},"endpoint":"do-not-export","credential":"do-not-export"}}],"edges":[{"source":"start","target":"task"}]}`, id, epoch)
}

func boundExternal(t *testing.T, doc map[string]any, idx int) (string, string) {
	t.Helper()
	data := doc["graph"].(map[string]any)["nodes"].([]any)[idx].(map[string]any)["data"].(map[string]any)
	binding := data["agent_binding"].(map[string]any)
	agent, _ := binding["agent_id"].(string)
	epoch, _ := binding["binding_epoch"].(string)
	return agent, epoch
}

// spec: workspace-engine-selection/preserve-external-agents-across-a-switch
func TestExternalWorkflowBindings(t *testing.T) {
	f := setup(t)
	first := externalFixture(f, "First", true)
	second := externalFixture(f, "Second", false)
	path := f.workflow("workflow")
	draft := path + "/draft"
	read := func() map[string]any { return f.call("GET", draft, "", 200) }
	body := `{"graph":` + externalCanvas(first, "forged") + `,"features":{}}`
	saved := f.call("POST", draft, body, 200)
	doc := read()
	agent, initial := boundExternal(t, doc, 1)
	if agent != first || uuid.Validate(initial) != nil || saved["hash"] != doc["hash"] {
		t.Fatal(doc)
	}
	next := f.call("POST", draft, strings.TrimSuffix(body, "}")+`,"hash":"`+doc["hash"].(string)+`"}`, 200)
	if _, epoch := boundExternal(t, read(), 1); epoch != initial {
		t.Fatal(epoch)
	}
	f.call("POST", path+"/publish", "{}", 200)
	version := f.call("GET", path+"/publish", "", 200)
	if id, epoch := boundExternal(t, version, 1); id != first || epoch != initial {
		t.Fatal(version)
	}
	// 1.21.1 can persist a graph from the first autosave without an epoch.
	// Both engines resolve the published binding from the version's row.
	pgtest.Exec(t, f.db, "UPDATE workflows SET graph=(graph::jsonb #- '{nodes,1,data,agent_binding,binding_epoch}')::text WHERE id=$1", version["id"])
	if id, epoch := boundExternal(t, f.call("GET", path+"/publish", "", 200), 1); id != first || epoch != initial {
		t.Fatal(id, epoch)
	}
	rebind := func(agent string, hash any, status int) map[string]any {
		return f.call("POST", draft+"/external-agent-bindings/task/rebind", fmt.Sprintf(`{"expected_hash":%q,"target_agent_id":%q}`, hash, agent), status)
	}
	swapped := rebind(second, next["hash"], 200)
	if id, epoch := boundExternal(t, read(), 1); id != second || epoch == initial || epoch != swapped["binding_epochs"].(map[string]any)["task"] {
		t.Fatal(swapped)
	}
	rebind(first, next["hash"], 409)
	f.call("POST", path+"/publish", "{}", 400)
	back := rebind(first, swapped["hash"], 200)
	if back["binding_epochs"].(map[string]any)["task"] == initial {
		t.Fatal("revived a prior session")
	}
	old := f.call("GET", path+"/publish", "", 200)
	if id, epoch := boundExternal(t, old, 1); id != first || epoch != initial {
		t.Fatal("rewrote the published version")
	}
	f.call("POST", path+"/"+version["id"].(string)+"/restore", "{}", 200)
	if id, epoch := boundExternal(t, read(), 1); id != first || epoch != back["binding_epochs"].(map[string]any)["task"] {
		t.Fatal(id, epoch)
	}
	root := strings.TrimSuffix(path, "/workflows")
	raw := f.call("GET", root+"/export?format=yaml&include_secret=true", "", 200)["data"].(string)
	if strings.Contains(raw, "do-not-export") || strings.Contains(raw, initial) || strings.Contains(raw, "sensitive-token") || !strings.Contains(raw, "original_reference") {
		t.Fatal("unsafe external export")
	}
	imported := f.importDSL(raw, "Same", "", 200)["app_id"].(string)
	copy := f.call("GET", "/apps/"+imported+"/workflows/draft", "", 200)
	if id, epoch := boundExternal(t, copy, 1); id != first || epoch == initial || epoch == "" {
		t.Fatal(copy)
	}
	foreign := f.importDSL(strings.ReplaceAll(raw, f.tenant, uuid.NewString()), "Cross", "", 200)
	if foreign["status"] != "completed-with-warnings" || !strings.Contains(externalJSON(foreign["warnings"]), "external_agent_unconnected") || !strings.Contains(externalJSON(foreign["warnings"]), "workflow.graph.nodes.task.data.agent_binding") {
		t.Fatal(foreign)
	}
	cross := foreign["app_id"].(string)
	crossPath := "/apps/" + cross + "/workflows"
	copy = f.call("GET", crossPath+"/draft", "", 200)
	if id, epoch := boundExternal(t, copy, 1); id != "" || epoch != "" {
		t.Fatal(copy)
	}
	f.call("POST", crossPath+"/publish", "{}", 400)
	lastHash := read()["hash"]
	pgtest.Exec(t, f.db, "UPDATE tenant_account_joins SET role='normal' WHERE tenant_id=$1", f.tenant)
	rebind(second, lastHash, 403)
}

func TestExternalRebindMatching(t *testing.T) {
	f := setup(t)
	agent := externalFixture(f, "New", true)
	path := f.workflow("workflow") + "/draft"
	node := func(id, workspace string) string {
		return fmt.Sprintf(`{"id":%q,"data":{"type":"agent","version":"2","agent_node_kind":"external_a2a","agent_task":"hi","agent_binding":{"original_reference":{"schema_version":1,"workspace_id":%q,"agent_id":"previous","display_name":"old"}}}}`, id, workspace)
	}
	body := `{"graph":{"nodes":[` + node("a", "one") + "," + node("b", "one") + "," + node("c", "two") + `],"edges":[]},"features":{}}`
	saved := f.call("POST", path, body, 200)
	resp := f.call("POST", path+"/external-agent-bindings/a/rebind", fmt.Sprintf(`{"expected_hash":%q,"target_agent_id":%q}`, saved["hash"], agent), 200)
	if fmt.Sprint(resp["node_ids"]) != "[a b]" {
		t.Fatal(resp)
	}
	doc := f.call("GET", path, "", 200)
	if id, _ := boundExternal(t, doc, 2); id != "" {
		t.Fatal("bound an unrelated reference")
	}
}
