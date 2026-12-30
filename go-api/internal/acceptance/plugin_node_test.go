package acceptance_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

func pluginNodeDaemon(t *testing.T) *mock.Daemon {
	return mock.New(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		if c.Path != "dispatch/llm/invoke" {
			if !mock.Model(w, c) {
				t.Errorf("unexpected %s", c.Path)
			}
			return
		}
		data := c.Body["data"].(object)
		messages := data["prompt_messages"].([]any)
		query := messages[len(messages)-1].(object)["content"].(string)
		if data["credentials"].(object)["api_key"] != "open-test" || c.Body["user_id"] == "caller" {
			t.Error("wrong callback principal or key")
		}
		tools, _ := data["tools"].([]any)
		content := `{"category_id": "1", "category_name": "demo", "topic": "billing"}`
		if strings.Contains(query, "bad reply") {
			content = "malformed"
		}
		delta := mock.Delta(0, content, "stop", object{"total_tokens": 0})
		if len(tools) > 0 {
			if tools[0].(object)["name"] != "extract_parameters" || data["stream"] != false {
				t.Error("extractor did not request a function")
			}
			if strings.Contains(query, "actual call") {
				m := delta["delta"].(object)["message"].(object)
				m["content"] = ""
				m["tool_calls"] = []object{{"type": "function", "id": "tool-id", "function": object{"name": "extract_parameters", "arguments": `{"topic":"billing"}`}}}
			}
		} else if data["stream"] != true {
			t.Error("classifier must stream")
		}
		mock.Send(w, delta)
	})
}

func pluginNodeInput() object {
	return object{"query": "help", "instruction": "task", "model": object{"provider": "demo", "name": "test-chat", "mode": "chat", "completion_params": object{}}, "classes": []object{{"id": "1", "name": "demo"}}, "parameters": []object{{"name": "topic", "type": "string", "description": "t", "required": true}}}
}

func TestPluginNodes(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, pluginNodeDaemon(t))
	d.env = append(d.env, "INNER_API_KEY_FOR_PLUGIN=gateway-key")
	d.start("api")
	d.Login()
	d.openModel()
	body := pluginNodeInput()
	body["tenant_id"], body["user_id"], body["credentials"] = d.Tenant, "caller", object{"api_key": "not-trusted"}
	invoke := func(kind, query string) object {
		t.Helper()
		body["query"] = query
		got := d.plugin("invoke/"+kind, body, 200)
		raw, _ := json.Marshal(got)
		if got["error"] != "" || strings.Contains(string(raw), "open-test") || strings.Contains(string(raw), "not-trusted") {
			t.Fatal(got["error"])
		}
		return got["data"].(object)
	}
	const classify = "question-classifier"
	const extract = "parameter-extractor"
	v := invoke(classify, "help")
	if v["outputs"].(object)["usage"].(object)["time_to_first_token"] == nil || v["process_data"].(object)["usage"].(object)["time_to_generate"] == nil || v["inputs"].(object)["query"] != "help" || v["outputs"].(object)["class_label"] != "CLASS 1" || v["outputs"].(object)["class_id"] != "1" || v["process_data"].(object)["finish_reason"] != "stop" {
		t.Fatal(v)
	}
	v = invoke(extract, "actual call")
	result := v["outputs"].(object)
	data := v["process_data"].(object)
	if result["__is_success"] != 1.0 || result["topic"] != "billing" || result["__usage"].(object)["currency"] != "USD" || data["tool_call"].(object)["id"] != "tool-id" || len(data["prompts"].([]any)) != 10 {
		t.Fatal(result)
	}
	if _, exists := data["finish_reason"]; exists {
		t.Fatal("unexpected finish_reason")
	}
	if v := invoke(classify, "bad reply"); v["inputs"] != nil || v["outputs"] != nil || v["process_data"] != nil {
		t.Fatal(v)
	}
	if v := invoke(extract, "bad reply")["outputs"].(object); v["__is_success"] != 0.0 || v["__reason"] == nil || v["topic"] != "" {
		t.Fatal(v)
	}
	body["parameters"] = []object{{"type": "string", "name": "__reason", "required": false, "description": "t"}}
	d.plugin("invoke/"+extract, body, 400)
	body["classes"] = []object{{"id": "x"}}
	d.plugin("invoke/"+classify, body, 400)
	var n int
	if err := db.QueryRow(t.Context(), "SELECT count(*) FROM workflow_runs WHERE tenant_id=$1", d.Tenant).Scan(&n); err != nil || n != 0 {
		t.Fatal(err, n)
	}
}
