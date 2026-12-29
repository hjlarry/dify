package acceptance_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestOpenReleaseCheck(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.start("api")
	d.Login()
	token := d.settingsToken()
	app := d.JSON("POST", "apps", object{"name": "Candidate", "mode": "workflow"}, 201)["id"].(string)
	base := openPrefix + "/apps/" + app
	path := base + "/release:check"
	_, resource := d.personal(app)
	d.json(resource, "GET", path, nil, 403)
	if got := d.json(token, "GET", path, nil, 404); got["code"] != "draft_not_found" {
		t.Fatal(got)
	}
	var hash any
	save := func(graph string, features object) {
		t.Helper()
		hash = d.JSON("POST", "apps/"+app+"/workflows/draft", object{"graph": json.RawMessage(graph), "features": features, "hash": hash}, 200)["hash"]
	}
	save(graphLLM, object{})
	read := d.openGrant("openapi:read", d.Tenant)
	result := d.json(read, "GET", path, nil, 200)
	issues, hints := result["issues"].([]any), result["hints"].([]any)
	if result["ready"] != false || len(issues) != 2 || issues[0].(object)["message"] != "Field required" || issues[1].(object)["code"] != "resource_unavailable" ||
		len(hints) != 2 || hints[0].(object)["op"] != "export.console_app.dsl" || hints[1].(object)["op"] != "test.console_app.workflow" {
		t.Fatal(result)
	}
	d.openModel()
	valid := strings.Replace(graphLLM, `"type":"llm"`, `"type":"llm","context":{"enabled":false}`, 1)
	save(valid, object{})
	result = d.json(token, "GET", path, nil, 200)
	changes := result["changes"].(object)
	if result["ready"] != false || len(result["issues"].([]any)) != 0 || len(result["hints"].([]any)) != 1 || changes["published"] != false || len(changes["nodes_added"].([]any)) != 3 {
		t.Fatal(result)
	}
	write := d.openGrant("openapi:write", d.Tenant)
	frames := d.stream(write, "POST", base+"/draft/workflow:run", object{})
	if frames[len(frames)-1]["data"].(object)["status"] != "succeeded" {
		t.Fatal(frames)
	}
	result = d.json(read, "GET", path, nil, 200)
	if result["ready"] != true || len(result["hints"].([]any)) != 0 || result["checks"].([]any)[1].(object)["passed"] != true {
		t.Fatal(result)
	}
	d.json(token, "POST", base+":publish", object{}, 200)
	result = d.json(token, "GET", path, nil, 200)
	changes = result["changes"].(object)
	if result["ready"] != true || changes["published"] != true || len(changes["nodes_changed"].([]any)) != 0 {
		t.Fatal(result)
	}
	save(valid, object{"opening_statement": "Hello"})
	result = d.json(token, "GET", path, nil, 200)
	if result["ready"] != false || result["changes"].(object)["features_changed"] != true || result["checks"].([]any)[1].(object)["passed"] != false {
		t.Fatal(result)
	}
	pgtest.Exec(t, db, "UPDATE apps SET enable_api=false WHERE id=$1", app)
	d.json(token, "GET", path, nil, 403)

	chat := d.JSON("POST", "apps", object{"name": "Chat", "mode": "advanced-chat"}, 201)["id"].(string)
	d.JSON("POST", "apps/"+chat+"/workflows/draft", object{"graph": json.RawMessage(graphLLM), "features": object{}}, 200)
	result = d.json(token, "GET", openPrefix+"/apps/"+chat+"/release:check", nil, 200)
	hint := result["hints"].([]any)[1].(object)
	if v, ok := hint["input"].(object)["query"]; !ok || v != nil || hint["op"] != "test.console_app.advanced_chat" || result["issues"].([]any)[0].(object)["code"] != "mode_incompatible" {
		t.Fatal(result)
	}
}
