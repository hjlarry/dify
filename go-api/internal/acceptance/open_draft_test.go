package acceptance_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestOpenDraft(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.start("api")
	d.Login()
	d.openModel()
	app := d.JSON("POST", "apps", object{"name": "Unpublished", "mode": "workflow"}, 201)["id"].(string)
	_, pat := d.personal(app)
	resource := d.appResourceKey(app)
	write := d.openGrant("openapi:write", d.Tenant)
	prefix := openPrefix + "/apps/" + app + "/draft/"
	path := prefix + "workflow:run"
	d.json(resource, "POST", path, object{}, 403)
	d.json(d.settingsToken(), "POST", path, object{}, 403)
	d.json(d.openGrant("openapi:read", d.Tenant), "POST", path, object{}, 403)
	if got := d.json(pat, "POST", path, object{}, 400); got["message"] != "invalid run input" {
		t.Fatal(got)
	}
	if got := d.json(pat, "POST", prefix+"advanced-chat:run", object{}, 422); got["code"] != "app_mode_mismatch" {
		t.Fatal(got)
	}
	d.JSON("POST", "apps/"+app+"/workflows/draft", object{"graph": json.RawMessage(graphLLM), "features": object{}}, 200)
	d.json(pat, "POST", path, object{"workflow_id": "anything"}, 422)
	for _, key := range []string{pat, write} {
		frames := d.stream(key, "POST", path, object{})
		end := frames[len(frames)-1]["data"].(object)
		if end["status"] != "succeeded" || end["outputs"].(object)["answer"] != "hello world" {
			t.Fatal(end)
		}
		var origin, actor, role, version string
		if err := db.QueryRow(t.Context(), "SELECT triggered_from,created_by::text,created_by_role,version FROM workflow_runs WHERE id=$1", frames[0]["workflow_run_id"]).Scan(&origin, &actor, &role, &version); err != nil || actor != d.Account || origin != "debugging" || version != "draft" || role != "account" {
			t.Fatal(err, actor, origin, role, version)
		}
	}
	const graph = `{"nodes":[{"id":"tool","data":{"type":"tool","provider_type":"builtin","provider_id":"demo","tool_name":"lookup","credential_source":"end_user","end_user_auth":{"purpose":"test","allowed_credential_types":["api-key"]}}}]}`
	pgtest.Exec(t, db, "UPDATE workflows SET graph=$1 WHERE app_id=$2 AND version='draft'", graph, app)
	blocked := d.json(pat, "POST", path, object{}, 400)
	if blocked["code"] != "test_credentials_not_ready" || blocked["hint"] == nil || blocked["details"].([]any)[0].(object)["type"] != "disconnected" || blocked["details"].([]any)[0].(object)["loc"].([]any)[1] != "tool" {
		t.Fatal(blocked)
	}
	pgtest.Exec(t, db, "UPDATE tenant_account_joins SET role='normal' WHERE account_id=$1", d.Account)
	if res := d.json(pat, "POST", path, object{}, 403); res["message"] != "insufficient workspace role" {
		t.Fatal(res)
	}
	pgtest.Exec(t, db, "UPDATE apps SET enable_api=false WHERE id=$1", app)
	if res := d.json(pat, "POST", path, object{}, 403); res["code"] != "service_api_disabled" {
		t.Fatal(res)
	}
}
func TestOpenDraftChat(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.start("api")
	d.Login()
	app := d.openChatApp("advanced-chat")
	_, pat := d.personal(app)
	pgtest.Exec(t, db, "UPDATE workflows SET graph=$1 WHERE app_id=$2 AND version='draft'", strings.Replace(openChatflowGraph, "{{#s.name#}}", "draft {{#s.name#}}", 1), app)
	path := openPrefix + "/apps/" + app + "/draft/advanced-chat:run"
	conversation := ""
	// DEBUGGER leaves the parent unset, so each new reply starts a new
	// thread within the same conversation, as in the 1.21.1 generator.
	for _, query := range []string{"hi", "again"} {
		expected := "draft Lee " + query + " (1)"
		frames := d.stream(pat, "POST", path, object{"query": query, "inputs": object{"name": "Lee"}, "conversation_id": conversation})
		var text strings.Builder
		for _, f := range frames {
			if f["event"] == "message" {
				text.WriteString(f["answer"].(string))
			}
		}
		last := frames[len(frames)-1]
		if last["event"] != "message_end" || text.String() != expected || last["hints"].([]any)[0].(object)["op"] != "test.console_app.advanced_chat" {
			t.Fatal(text.String(), last)
		}
		if conversation != "" && last["conversation_id"] != conversation {
			t.Fatal("lost draft conversation")
		}
		conversation = last["conversation_id"].(string)
	}
}

func TestOpenDraftNode(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.start("api")
	d.Login()
	d.openModel()
	app, _ := d.publish(graphLLM)
	_, pat := d.personal("")
	path := func(app, mode, node string) string {
		return openPrefix + "/apps/" + app + "/draft/" + mode + "/nodes/" + node + ":run"
	}
	w := func(node string) string { return path(app, "workflow", node) }
	d.json(d.appResourceKey(app), "POST", w("start"), object{}, 403)
	d.json(d.openGrant("openapi:read", d.Tenant), "POST", w("start"), object{}, 403)
	if res := d.json(pat, "POST", w("missing"), object{}, 404); res["code"] != "node_not_found" {
		t.Fatal(res)
	}
	empty := d.JSON("POST", "apps", object{"name": "New", "mode": "workflow"}, 201)["id"].(string)
	if res := d.json(pat, "POST", path(empty, "workflow", "missing"), object{}, 404); res["code"] != "draft_not_found" {
		t.Fatal(res)
	}
	d.json(pat, "POST", w("start"), object{"query": "not chat"}, 422)
	d.json(pat, "POST", w("start"), object{"inputs": object{"ignored": "ok"}}, 200)
	if result := d.json(pat, "POST", w("model"), object{}, 200); result["status"] != "succeeded" || result["outputs"].(object)["text"] != "hello world" {
		t.Fatal(result)
	}
	for key, expected := range map[string]string{"": "hello world", "#model.text#": "override", "end.#model.text#": "override"} {
		inputs := object{}
		if key != "" {
			inputs[key] = expected
		}
		if result := d.json(pat, "POST", w("end"), object{"inputs": inputs}, 200); result["outputs"].(object)["answer"] != expected {
			t.Fatal(result)
		}
	}
	bad := d.json(pat, "POST", w("end"), object{"inputs": object{"unknown": "x"}}, 400)
	if bad["code"] != "bad_request" || bad["message"] != "The node does not read inputs ['unknown']. It reads: ['#model.text#']" {
		t.Fatal(bad)
	}
	pgtest.Exec(t, db, `UPDATE workflows SET graph='{"nodes":[{"id":"each","data":{"type":"iteration"}}]}' WHERE app_id=$1 AND version='draft'`, app)
	if res := d.json(pat, "POST", w("each"), object{}, 400); res["code"] != "bad_request" || !strings.Contains(res["message"].(string), "full draft run") {
		t.Fatal(res)
	}
	chat := d.openChatApp("advanced-chat")
	answer := path(chat, "advanced-chat", "a")
	d.json(pat, "POST", answer, object{"query": nil}, 422)
	res := d.json(pat, "POST", answer, object{"query": "hello", "inputs": object{"#s.name#": "Lee"}}, 200)
	if res["status"] != "succeeded" || res["outputs"].(object)["answer"] != "Lee hello (1)" {
		t.Fatal(res)
	}
	var runs int
	if err := db.QueryRow(t.Context(), "SELECT count(*) FROM workflow_runs").Scan(&runs); err != nil || runs != 0 {
		t.Fatal("single step created full run", runs, err)
	}
}
