package acceptance_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

func classicForm() object {
	return object{"model": object{"name": "test-chat", "provider": "demo", "mode": "completion", "completion_params": object{}}, "pre_prompt": "Answer briefly."}
}

func TestClassicModelJourney(t *testing.T) {
	const sample = "ab-secret-token-89"
	var rounds, tools atomic.Int32
	daemon := mock.New(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		data, _ := c.Body["data"].(object)
		switch c.Path {
		case "management/tool":
			params := []object{{"name": "query", "type": "string", "form": "llm", "required": true}, {"name": "key", "type": "secret-input", "form": "form", "required": true}, {"name": "region", "type": "string", "form": "form"}}
			lookup := object{"identity": object{"name": "lookup"}, "description": object{"llm": "Find"}, "parameters": params}
			mock.Reply(w, object{"provider": "demo", "plugin_id": "langgenius/demo", "plugin_unique_identifier": mock.Identifier,
				"declaration": object{"identity": object{"name": "demo"}, "tools": []object{lookup}}})
		case "dispatch/llm/invoke":
			raw, _ := json.Marshal(data)
			if bytes.Contains(raw, []byte(sample)) {
				t.Error("secret in model request")
			}
			if rounds.Add(1) == 1 {
				delta := mock.Delta(0, "search", "tool_calls", object{"prompt_tokens": 3, "completion_tokens": 2, "total_tokens": 5})
				delta["delta"].(object)["message"].(object)["tool_calls"] = []object{{"id": "call", "type": "function", "function": object{"name": "lookup", "arguments": `{"query":"go"}`}}}
				mock.Send(w, delta)
			} else {
				mock.Send(w, mock.Delta(0, "found", "stop", object{"prompt_tokens": 6, "completion_tokens": 1, "total_tokens": 7}))
			}
		case "dispatch/tool/invoke":
			params, _ := data["tool_parameters"].(object)
			if params["key"] != sample || params["region"] != "cn" || params["query"] != "go" {
				t.Error("tool did not receive bound configuration")
			}
			tools.Add(1)
			mock.Send(w, object{"type": "text", "message": object{"text": "matches"}})
		default:
			if !mock.Model(w, c) {
				t.Error(c.Path)
				http.NotFound(w, r)
			}
		}
	})
	db := pgtest.Open(t)
	d := isolated(t, db, daemon)
	d.start("api")
	d.Login()
	d.JSON("POST", current+"model-providers/"+mock.Provider+"/credentials", object{"credentials": object{"api_key": "fixture-key"}}, 201)
	id := d.JSON("POST", "apps", object{"name": "Classic", "mode": "agent-chat"}, 201)["id"].(string)
	root := "apps/" + id
	body := classicForm()
	params := object{"key": sample, "region": "cn"}
	body["agent_mode"] = object{"enabled": true, "strategy": "function_call", "max_iteration": 1, "tools": []object{{
		"enabled": true, "provider_type": "builtin", "provider_id": "demo", "tool_name": "lookup", "tool_parameters": params,
	}}}
	save := func(code int) {
		t.Helper()
		if obj := d.JSON("POST", root+"/model-config", body, code); code == 200 && obj["result"] != "success" {
			t.Fatal(obj)
		}
	}
	saved := func() string {
		t.Helper()
		var cipher string
		if err := db.QueryRow(t.Context(), `SELECT m.agent_mode::jsonb #>> '{tools,0,tool_parameters,key}' FROM apps a JOIN app_model_configs m ON a.app_model_config_id=m.id WHERE a.id=$1 AND m.app_id=$1`, id).Scan(&cipher); err != nil {
			t.Fatal(err)
		}
		return cipher
	}
	save(200)
	cipher := saved()
	if len(cipher) < 64 || strings.Contains(cipher, sample) {
		t.Fatal("tool value persisted unencrypted")
	}
	app := d.JSON("GET", root, nil, 200)
	encoded, _ := json.Marshal(app)
	if bytes.Contains(encoded, []byte(sample)) || bytes.Contains(encoded, []byte(cipher)) {
		t.Fatal("secret in editor")
	}
	cfg := app["model_config"].(object)
	model := cfg["model"].(object)
	if model["provider"] != mock.Provider || model["mode"] != "chat" || len(model["completion_params"].(object)["stop"].([]any)) != 0 {
		t.Fatal("model was not normalized")
	}
	visible := cfg["agent_mode"].(object)["tools"].([]any)[0].(object)["tool_parameters"].(object)
	if visible["key"] != "ab"+strings.Repeat("*", len(sample)-4)+"89" || visible["region"] != "cn" {
		t.Fatal("incorrect masked parameters")
	}
	params["key"] = visible["key"]
	save(200)
	if saved() != cipher {
		t.Fatal("unchanged credential resealed")
	}
	params["key"] = "xy**********42"
	save(409)
	if saved() != cipher {
		t.Fatal("stale mask overwritten")
	}
	if rounds.Load() != 0 || tools.Load() != 0 {
		t.Fatal("saving invoked model or tool")
	}
	key := d.JSON("POST", root+"/api-keys", object{}, 201)["token"].(string)
	raw, _ := d.service(key, "POST", "/v1/chat-messages", object{"inputs": object{}, "query": "look up go", "user": "visitor", "response_mode": "blocking", "auto_generate_name": false}, 200)
	if bytes.Contains(raw, []byte(sample)) || bytes.Contains(raw, []byte(cipher)) || !bytes.Contains(raw, []byte("found")) || rounds.Load() != 2 || tools.Load() != 1 {
		t.Fatalf("runtime roundtrip: %d model requests, %d tool calls", rounds.Load(), tools.Load())
	}
	params["key"] = "other-credential"
	save(200)
	if saved() == cipher {
		t.Fatal("new key not persisted")
	}
	bad := classicForm()
	bad["model"].(object)["name"] = "unknown"
	d.JSON("POST", root+"/model-config", bad, 400)
	d.JSON("POST", root+"/model-config", object{}, 422)
	chat := d.JSON("POST", "apps", object{"name": "Chat", "mode": "chat"}, 201)["id"].(string)
	d.JSON("POST", "apps/"+chat+"/model-config", classicForm(), 200)
	flow := d.JSON("POST", "apps", object{"name": "Flow", "mode": "advanced-chat"}, 201)["id"].(string)
	d.JSON("POST", "apps/"+flow+"/model-config", object{}, 404)
	pgtest.Exec(t, db, "UPDATE tenant_account_joins SET role='normal' WHERE tenant_id=$1 AND account_id=$2", d.Tenant, d.Account)
	save(403)
}
