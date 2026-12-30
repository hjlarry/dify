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
	const temporary = "debug-secret-key"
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
			if bytes.Contains(raw, []byte(sample)) || bytes.Contains(raw, []byte(temporary)) {
				t.Error("secret in model request")
			}
			if rounds.Add(1)%2 == 1 {
				delta := mock.Delta(0, "search", "tool_calls", object{"prompt_tokens": 3, "completion_tokens": 2, "total_tokens": 5})
				delta["delta"].(object)["message"].(object)["tool_calls"] = []object{{"id": "call", "type": "function", "function": object{"name": "lookup", "arguments": `{"query":"go"}`}}}
				mock.Send(w, delta)
			} else {
				mock.Send(w, mock.Delta(0, "found", "stop", object{"prompt_tokens": 6, "completion_tokens": 1, "total_tokens": 7}))
			}
		case "dispatch/tool/invoke":
			params, _ := data["tool_parameters"].(object)
			want := sample
			if tools.Load() == 1 {
				want = temporary
			}
			if params["key"] != want || params["region"] != "cn" || params["query"] != "go" {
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
	params["key"] = temporary
	debug := object{"inputs": object{}, "query": "preview", "response_mode": "blocking", "auto_generate_name": false, "model_config": body}
	result := d.JSON("POST", root+"/chat-messages", debug, 200)
	if tools.Load() != 2 || rounds.Load() != 4 || saved() != cipher {
		t.Fatal("debug execution affected saved tools")
	}
	var isolated bool
	err := db.QueryRow(t.Context(), `SELECT
        strpos(c.override_model_configs,$2)=0 AND strpos(m.override_model_configs,$2)=0
        AND (m.override_model_configs::jsonb#>>'{retriever_resource,enabled}')::boolean
        AND length(m.override_model_configs::jsonb#>>'{agent_mode,tools,0,tool_parameters,key}')>64
        FROM messages m JOIN conversations c ON c.id=m.conversation_id WHERE m.id=$1`, result["message_id"], temporary).Scan(&isolated)
	if err != nil || !isolated {
		t.Fatal(err, "plaintext or missing debugger config")
	}
	detail := d.JSON("GET", root+"/chat-conversations/"+result["conversation_id"].(string), nil, 200)
	log, _ := json.Marshal(detail)
	if bytes.Contains(log, []byte(temporary)) || !bytes.Contains(log, []byte("de"+strings.Repeat("*", len(temporary)-4)+"ey")) {
		t.Fatal("debug detail is not masked")
	}
	params["key"] = visible["key"]
	d.JSON("POST", root+"/chat-messages", debug, 200)
	if tools.Load() != 3 || saved() != cipher {
		t.Fatal("masked preview did not reuse saved credential")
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

func TestConvertChatJourney(t *testing.T) {
	var calls atomic.Int32
	daemon := mock.New(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		if c.Path == "dispatch/llm/invoke" {
			round := calls.Add(1)
			data := c.Body["data"].(object)
			prompt, _ := json.Marshal(data["prompt_messages"])
			expected := []string{"Discuss 海洋", "How deep?"}
			if round == 2 {
				expected = []string{"Discuss Arctic", "narwhal", "Pond Inlet"}
			}
			for _, phrase := range expected {
				if !bytes.Contains(prompt, []byte(phrase)) {
					t.Errorf("prompt missing %q: %s", phrase, prompt)
				}
			}
			if bytes.Contains(prompt, []byte("{{")) {
				t.Errorf("converted prompt: %s", prompt)
			}
		}
		if !mock.Model(w, c) {
			t.Error("unexpected daemon call", c.Path)
			http.NotFound(w, r)
		}
	})
	d := isolated(t, pgtest.Open(t), daemon)
	d.start("api")
	d.Login()
	d.JSON("POST", current+"model-providers/"+mock.Provider+"/credentials", object{"credentials": object{"api_key": "fixture-key"}}, 201)
	src := d.JSON("POST", "apps", object{"name": "Classic", "mode": "chat"}, 201)["id"].(string)
	root := "apps/" + src
	d.JSON("POST", root+"/convert-to-workflow", object{}, 400)
	form := classicForm()
	form["pre_prompt"] = "Discuss {{topic}}"
	form["user_input_form"] = []object{{"text-input": object{"label": "Topic", "variable": "topic", "required": true}}}
	form["opening_statement"] = "Welcome"
	d.JSON("POST", root+"/model-config", form, 200)
	d.JSON("POST", root+"/convert-to-workflow", object{"name": 12}, 422)
	result := d.JSON("POST", root+"/convert-to-workflow", object{"name": "Chatflow", "mode": "workflow", "icon": "🐳"}, 200)
	newid, ok := result["new_app_id"].(string)
	if !ok || newid == "" || newid == src || len(result["permission_keys"].([]any)) == 0 {
		t.Fatal(result)
	}
	path := "apps/" + newid
	meta := d.JSON("GET", path, nil, 200)
	if meta["mode"] != "advanced-chat" || meta["name"] != "Chatflow" || meta["icon"] != "🐳" || meta["icon_background"] != "#FFEAD5" {
		t.Fatal("converted metadata", meta)
	}
	d.JSON("POST", path+"/convert-to-workflow", object{}, 404)
	draft := d.JSON("GET", path+"/workflows/draft", nil, 200)
	if draft["features"].(object)["opening_statement"] != "Welcome" || len(draft["graph"].(object)["nodes"].([]any)) != 3 {
		t.Fatal("missing converted draft")
	}
	d.JSON("POST", path+"/workflows/publish", object{}, 200)
	key := d.JSON("POST", path+"/api-keys", object{}, 201)["token"].(string)
	raw, _ := d.service(key, "POST", "/v1/chat-messages", object{"inputs": object{"topic": "海洋"}, "query": "How deep?", "user": "visitor", "response_mode": "blocking", "auto_generate_name": false}, 200)
	var resp object
	if json.Unmarshal(raw, &resp) != nil || resp["answer"] != "hello world" || calls.Load() != 1 {
		t.Fatalf("chatflow execution: %s (%d model invocations)", raw, calls.Load())
	}
	original := d.JSON("GET", root, nil, 200)
	if original["mode"] != "chat" || original["name"] != "Classic" || original["model_config"].(object)["pre_prompt"] != "Discuss {{topic}}" {
		t.Fatal("source changed")
	}
	conversation := resp["conversation_id"].(string)
	remove := "/v1/conversations/" + conversation
	d.service(key, "DELETE", remove, object{"user": "other"}, 404)
	d.service(key, "DELETE", remove, object{"user": "visitor"}, 204)
	var queued bool
	if err := d.Storage.PG.QueryRow(t.Context(), `SELECT EXISTS(SELECT FROM conversations c JOIN go_conversation_deletions q
        ON c.id=q.conversation_id AND c.app_id=q.app_id WHERE c.id=$1 AND c.is_deleted)`, conversation).Scan(&queued); err != nil || !queued {
		t.Fatal("missing durable cleanup", err)
	}
	d.start("worker")
	d.await("conversation message cleanup", func() bool {
		var removed bool
		err := d.Storage.PG.QueryRow(t.Context(), `SELECT NOT EXISTS(SELECT FROM conversations WHERE id=$1)
            AND NOT EXISTS(SELECT FROM messages WHERE conversation_id=$1)
            AND NOT EXISTS(SELECT FROM go_conversation_deletions WHERE conversation_id=$1)`, conversation).Scan(&removed)
		return err == nil && removed
	})
	d.service(key, "DELETE", remove, object{"user": "visitor"}, 404)
	ds := d.JSON("POST", "datasets", object{"name": "Expeditions", "indexing_technique": "economy"}, 201)["id"].(string)
	dsKey := d.JSON("POST", "datasets/api-keys", object{"dataset_ids": []string{ds}}, 200)["token"].(string)
	collection := "/v1/datasets/" + ds
	doc := d.json(dsKey, "POST", collection+"/document/create-by-text", object{"name": "Guide", "text": "The narwhal lives near Pond Inlet.", "indexing_technique": "economy", "process_rule": object{"mode": "automatic"}}, 200)["document"].(object)["id"].(string)
	d.await("converted app dataset", func() bool {
		return d.json(dsKey, "GET", collection+"/documents/"+doc, nil, 200)["display_status"] == "available"
	})
	form["dataset_configs"] = object{"retrieval_model": "multiple", "top_k": 2, "reranking_enabled": false, "datasets": object{"strategy": "router", "datasets": []object{{"dataset": object{"enabled": true, "id": ds}}}}}
	form["retriever_resource"] = object{"enabled": true}
	d.JSON("POST", root+"/model-config", form, 200)
	again := d.JSON("POST", root+"/convert-to-workflow", object{}, 200)
	path = "apps/" + again["new_app_id"].(string)
	if meta = d.JSON("GET", path, nil, 200); meta["name"] != "Default Name" || meta["icon"] != "🤖" {
		t.Fatal("conversion defaults", meta)
	}
	d.JSON("POST", path+"/workflows/publish", object{}, 200)
	key = d.JSON("POST", path+"/api-keys", object{}, 201)["token"].(string)
	reply := d.json(key, "POST", "/v1/chat-messages", object{"inputs": object{"topic": "Arctic"}, "query": "narwhal", "user": "visitor", "response_mode": "blocking", "auto_generate_name": false}, 200)
	if reply["answer"] != "hello world" || calls.Load() != 2 {
		t.Fatal("converted retrieval", reply, calls.Load())
	}
	meta, _ = reply["metadata"].(object)
	sources, _ := meta["retriever_resources"].([]any)
	if len(sources) != 1 || sources[0].(object)["document_id"] != doc || sources[0].(object)["dataset_id"] != ds {
		t.Fatal("missing chatflow citations", meta)
	}
}
