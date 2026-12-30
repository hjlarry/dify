package acceptance_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func pluginToolReply(t *testing.T, w http.ResponseWriter, c mock.Call) {
	data := c.Body["data"].(object)
	args := data["tool_parameters"].(object)
	user, _ := c.Body["user_id"].(string)
	if uuid.Validate(user) != nil || data["credentials"].(object)["api_key"] != "opaque-key" || data["tool"] != "lookup" || args["limit"] != 3.0 {
		t.Error("invalid tool dispatch")
	}
	mock.Send(w, object{"type": "text", "message": object{"text": args["q"]}})
	if args["q"] == "broken" {
		mock.Send(w, object{"internal": "private"})
		return
	}
	mock.Send(w, object{"type": "json", "message": object{"json_object": object{"ok": true}}})
	mock.Send(w, object{"type": "blob", "message": object{"blob": []byte("sample")}, "meta": object{"filename": "output.txt", "mime_type": "text/plain"}})
	mock.Send(w, object{"type": "variable", "message": object{"variable_name": "phase", "variable_value": "ready", "stream": false}})
}

func (d *deployment) pluginToolRequest() object {
	token := d.settingsToken()
	base := openPrefix + "/workspaces/" + d.Tenant + "/tool-providers/langgenius/demo/demo/credentials"
	row := d.json(token, "POST", base, object{"credentials": object{"api_key": "opaque-key"}}, 201)
	return object{"tenant_id": d.Tenant, "user_id": "caller", "tool_type": "builtin", "provider": "langgenius/demo/demo", "tool": "lookup", "tool_parameters": object{"q": "query"}, "credential_id": row["id"]}
}

func (d *deployment) pluginWorkflowRequest() object {
	token := d.settingsToken()
	child, _ := d.publish(childGraph)
	base := openPrefix + "/workspaces/" + d.Tenant + "/workflow-tools"
	body := object{"workflow_app_id": child, "name": "pick", "label": "Choose", "description": "Select one", "icon": object{"background": "#FFF", "content": "A"},
		"parameters": []object{{"name": "left", "description": "First", "form": "llm"}, {"name": "right", "description": "Second", "form": "llm"}}, "labels": []string{"search"}}
	key := d.json(token, "POST", base, body, 201)["workflow_tool_id"]
	return object{"tenant_id": d.Tenant, "user_id": "caller", "tool_type": "workflow", "provider": key, "tool": "pick", "tool_parameters": object{"left": "blue", "right": "amber"}}
}

func TestPluginWorkflowTool(t *testing.T) {
	d := isolated(t, pgtest.Open(t), modelDaemon(t))
	d.env = append(d.env, "INNER_API_KEY_FOR_PLUGIN=gateway-key")
	d.start("api")
	d.Login()
	input := d.pluginWorkflowRequest()
	events := d.pluginStream("invoke/tool", input)
	b, _ := json.Marshal(events)
	if len(events) != 3 || !strings.Contains(string(b), `"choice":"blue"`) || events[0]["data"].(object)["message"].(object)["variable_value"] != "blue" {
		t.Fatal(events)
	}
	input["tool"] = "other"
	if e := d.pluginStream("invoke/tool", input); len(e) != 1 || e[0]["data"] != nil || e[0]["error"] == "" {
		t.Fatal(e)
	}
}

func TestPluginTool(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, toolCatalogDaemon(t))
	d.env = append(d.env, "INNER_API_KEY_FOR_PLUGIN=gateway-key")
	d.start("api")
	d.Login()
	input := d.pluginToolRequest()
	input["credentials"] = object{"api_key": "ignored"}
	const route = "invoke/tool"
	send := func() []object {
		t.Helper()
		events := d.pluginStream(route, input)
		b, _ := json.Marshal(events)
		if strings.Contains(string(b), "opaque-key") || strings.Contains(string(b), "private") {
			t.Fatal("tool data exposed a credential or daemon failure")
		}
		return events
	}
	events := send()
	if len(events) != 4 {
		t.Fatal(events)
	}
	for i, kind := range []string{"text", "json", "binary_link", "variable"} {
		if events[i]["error"] != "" || events[i]["data"].(object)["type"] != kind {
			t.Fatal(events)
		}
	}
	if events[0]["data"].(object)["message"].(object)["text"] != "query" || events[1]["data"].(object)["message"].(object)["json_object"].(object)["ok"] != true {
		t.Fatal(events)
	}
	file := events[2]["data"].(object)
	id := file["meta"].(object)["tool_file_id"].(string)
	if uuid.Validate(id) != nil || file["message"].(object)["text"] != "/files/tools/"+id+".txt" {
		t.Fatal(file)
	}
	var user string
	if err := db.QueryRow(t.Context(), `SELECT f.user_id::text FROM tool_files f JOIN end_users u ON f.user_id=u.id AND f.tenant_id=u.tenant_id
 WHERE f.id=$1 AND f.tenant_id=$2 AND u.session_id='caller' AND f.conversation_id IS NULL`, id, d.Tenant).Scan(&user); err != nil {
		t.Fatal(err)
	}
	meta := d.plugin("download/file/request", object{"tenant_id": d.Tenant, "user_id": user, "invoke_from": "service-api", "user_from": "end-user", "file": object{"transfer_method": "tool_file", "reference": engine.FileReference(id)}}, 200)["data"].(object)
	b, _ := d.service("", "GET", strings.TrimPrefix(meta["download_url"].(string), d.URL), nil, 200)
	if string(b) != "sample" {
		t.Fatal("unexpected tool file contents")
	}
	input["tool_parameters"] = object{"q": "broken"}
	if e := send(); len(e) != 2 || e[1]["error"] != "Tool invocation failed." || e[1]["data"] != nil {
		t.Fatal(e)
	}
	input["credential_id"] = uuid.NewString()
	if e := send(); len(e) != 1 || e[0]["error"] == "" {
		t.Fatal(e)
	}
	timeInput := object{"tenant_id": d.Tenant, "user_id": "caller", "tool_type": "builtin", "provider": "time", "tool": "current_time", "tool_parameters": object{"format": "clock", "timezone": "UTC"}}
	if events := d.pluginStream(route, timeInput); len(events) != 1 || events[0]["error"] != "" || events[0]["data"].(object)["message"].(object)["text"] != "clock" {
		t.Fatal(events)
	}
	input["tool_type"] = "plugin"
	d.plugin(route, input, 400)
}
