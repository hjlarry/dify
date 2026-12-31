package acceptance_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

func TestPluginModels(t *testing.T) {
	var schemas atomic.Int32
	var conflict atomic.Bool
	daemon := mock.New(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		if c.Path == "management/models/bindings" && conflict.Load() {
			mock.Reply(w, []object{{"provider": "demo", "plugin_id": "langgenius/demo", "plugin_unique_identifier": mock.Identifier}, {"provider": "demo", "plugin_id": "langgenius/demo", "plugin_unique_identifier": strings.Replace(mock.Identifier, "1.0.0", "1.0.1", 1)}})
			return
		}
		if c.Path == "dispatch/model/schema" {
			schemas.Add(1)
			mock.Send(w, object{"model_schema": object{"model": "test-chat", "model_type": "llm", "model_properties": object{"context_size": 8192}, "parameter_rules": []object{{"name": "max_tokens", "default": 256, "max": 2048}, {"name": "output", "max": 1024, "use_template": "max_tokens"}}}})
			return
		}
		if !mock.Models(w, c, object{"model": "archived", "model_type": "llm", "deprecated": true}, object{"model": "vector", "model_type": "text-embedding"}) {
			t.Errorf("unexpected %s", c.Path)
			http.NotFound(w, r)
		}
	})
	d := isolated(t, pgtest.Open(t), daemon)
	d.env = append(d.env, "INNER_API_KEY_FOR_PLUGIN=gateway-key")
	d.start("api")
	d.Login()
	const route = "invoke/model-catalog"
	input := object{"tenant_id": d.Tenant, "user_id": "u", "model_type": "llm", "limit": 1}
	page := func() object {
		t.Helper()
		got := d.plugin(route, input, 200)
		b, err := json.Marshal(got)
		if err != nil || strings.Contains(string(b), "open-test") || got["error"] != "" {
			t.Fatal(err, got["error"])
		}
		return got["data"].(object)
	}
	if got := page(); len(got["items"].([]any)) != 0 {
		t.Fatal(got)
	}
	d.openModel()
	before := schemas.Load()
	got := page()
	first := got["items"].([]any)[0].(object)
	if first["model"] != "archived" || first["capabilities"].(object)["deprecated"] != true || first["token_limits"] != nil || got["next_offset"] != float64(1) {
		t.Fatal(got)
	}
	input["offset"] = 1
	got = page()
	item := got["items"].([]any)[0].(object)
	if item["provider"] != "demo" || item["plugin_id"] != "langgenius/demo" || item["plugin_unique_identifier"] != mock.Identifier || item["model"] != "test-chat" || got["next_offset"] != nil || schemas.Load() != before {
		t.Fatal(got)
	}
	input["offset"] = 0
	input["model"] = "test-chat"
	input["provider"] = "demo"
	got = page()
	limits := got["items"].([]any)[0].(object)["token_limits"].(object)
	if limits["context_tokens"] != float64(8192) || limits["max_output_tokens"] != float64(1024) || limits["output_parameter"] != "output" || schemas.Load() != before+1 {
		t.Fatal(got)
	}
	input["model_type"] = "text-embedding"
	input["model"] = "vector"
	if v := page()["items"].([]any)[0].(object); v["token_limits"] != nil || schemas.Load() != before+1 {
		t.Fatal(v)
	}
	input["limit"] = 101
	d.plugin(route, input, 400)
	input["limit"] = 1
	conflict.Store(true)
	if v := d.plugin(route, input, 200); v["error"] == "" || v["data"] != nil {
		t.Fatal(v)
	}
}

func pluginVectorDaemon(t *testing.T) *mock.Daemon {
	return mock.New(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		if mock.Models(w, c, object{"model": "vector", "model_type": "text-embedding"}, object{"model": "ranking", "model_type": "rerank"}) {
			return
		}
		data, _ := c.Body["data"].(object)
		credentials, _ := data["credentials"].(object)
		if credentials["api_key"] != "open-test" || c.Body["user_id"] == nil || c.Body["user_id"] == "caller" {
			t.Error("wrong model credentials or actor")
		}
		switch c.Path {
		case "dispatch/text_embedding/invoke", "dispatch/multimodal_embedding/invoke":
			texts, _ := data["texts"].([]any)
			if len(texts) > 0 && texts[0] == "rate-limit" {
				http.Error(w, "internal details", http.StatusTooManyRequests)
				return
			}
			docs, _ := data["documents"].([]any)
			if len(docs) > 0 {
				if _, ok := docs[0].(object)["file_id"]; ok {
					t.Error("null file id retained")
				}
			}
			vectors := make([][]float64, max(len(texts), len(docs)))
			for i := range vectors {
				vectors[i] = []float64{0.1, 0.3}
			}
			mock.Send(w, object{"model": "actual", "embeddings": vectors, "usage": object{"tokens": 3, "total_tokens": 3, "currency": "USD", "latency": 0.03, "unit_price": 0.1, "price_unit": "0.001", "total_price": 0, "extra": "hidden"}, "extra": "hidden"})
		case "dispatch/rerank/invoke":
			mock.Send(w, object{"model": "ranking", "docs": []object{{"index": 1, "text": "two", "score": 0.95, "extra": "hidden"}}})
		default:
			t.Errorf("unexpected %s", c.Path)
			http.NotFound(w, r)
		}
	})
}

func TestPluginVectors(t *testing.T) {
	daemon := pluginVectorDaemon(t)
	d := isolated(t, pgtest.Open(t), daemon)
	d.env = append(d.env, "INNER_API_KEY_FOR_PLUGIN=gateway-key")
	d.start("api")
	d.Login()
	d.openModel()
	call := func(kind, model string, input object, status int) object {
		t.Helper()
		input["tenant_id"], input["user_id"], input["provider"], input["model"] = d.Tenant, "caller", "demo", model
		input["credentials"] = object{"api_key": "ignored"}
		out := d.plugin("invoke/"+kind, input, status)
		raw, _ := json.Marshal(out)
		if strings.Contains(string(raw), "hidden") || strings.Contains(string(raw), "internal details") {
			t.Fatal("private metadata returned")
		}
		return out
	}
	for _, kind := range []string{"text-embedding", "multimodal-embedding"} {
		out := call(kind, "vector", object{"texts": []string{"first"}, "input_type": "query", "documents": []object{{"content": "first", "content_type": "text", "file_id": nil}}}, 200)
		if out["error"] != "" {
			t.Fatal(out)
		}
		data := out["data"].(object)
		if data["model"] != "actual" || data["usage"].(object)["unit_price"] != "0.1" || len(data["embeddings"].([]any)) != 1 {
			t.Fatal(data)
		}
	}
	batch := call("text-embedding", "vector", object{"texts": []string{"one", "two", "three"}}, 200)
	if batch["error"] != "" || len(batch["data"].(object)["embeddings"].([]any)) != 3 {
		t.Fatal(batch)
	}
	call("multimodal-embedding", "vector", object{"documents": []object{{"content": "one", "content_type": "text", "extra": true}}}, 400)
	call("text-embedding", "vector", object{"texts": []any{true}}, 400)
	call("text-embedding", "vector", object{"texts": []string{"t"}, "model_type": "llm"}, 400)
	out := call("text-embedding", "vector", object{"texts": []string{"rate-limit"}}, 200)
	if out["data"] != nil || out["status"] != float64(429) || out["error_code"] != "rate_limited" || out["retryable"] != true {
		t.Fatal(out)
	}
	out = call("rerank", "ranking", object{"query": "two", "docs": []string{"one", "two"}, "top_n": 1, "score_threshold": 0.5}, 200)
	if out["error"] != "" || out["data"].(object)["docs"].([]any)[0].(object)["index"] != float64(1) {
		t.Fatal(out)
	}
}

func pluginMediaDaemon(t *testing.T) *mock.Daemon {
	return mock.New(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		switch c.Path {
		case "dispatch/speech2text/invoke":
			if c.Body["data"].(object)["file"] != "49443300ffab" {
				t.Error("changed audio")
			}
			mock.Send(w, object{"result": "sample"})
		case "dispatch/tts/invoke":
			mock.Send(w, object{"result": "49"})
			mock.Send(w, object{"result": "443300ffab"})
		case "dispatch/moderation/invoke":
			mock.Send(w, object{"result": c.Body["data"].(object)["text"] == "match"})
		default:
			if !mock.Models(w, c, object{"model": "voice", "model_type": "tts"}, object{"model": "speech", "model_type": "speech2text"}, object{"model": "review", "model_type": "moderation"}) {
				t.Errorf("unexpected %s", c.Path)
				http.NotFound(w, r)
			}
		}
	})
}

func TestPluginMedia(t *testing.T) {
	d := isolated(t, pgtest.Open(t), pluginMediaDaemon(t))
	d.env = append(d.env, "INNER_API_KEY_FOR_PLUGIN=gateway-key")
	d.start("api")
	d.Login()
	d.openModel()
	body := object{"tenant_id": d.Tenant, "user_id": "caller", "provider": "demo", "model": "voice", "content_text": "hello", "voice": "one"}
	rows := d.pluginStream("invoke/tts", body)
	if len(rows) != 2 {
		t.Fatal(rows)
	}
	var audio string
	for _, item := range rows {
		chunk := item["data"].(object)
		if chunk["mime_type"] != "audio/mpeg" {
			t.Fatal(chunk)
		}
		audio += chunk["result"].(string)
	}
	if audio != "49443300ffab" {
		t.Fatal(audio)
	}
	body["model"] = "speech"
	for _, raw := range []string{audio, "343934343333303066666162"} {
		body["file"] = raw
		if got := d.plugin("invoke/speech2text", body, 200); got["error"] != "" || got["data"].(object)["result"] != "sample" {
			t.Fatal(got)
		}
	}
	body["file"] = "not audio"
	d.plugin("invoke/speech2text", body, 400)
	body["model"] = "review"
	for _, text := range []string{"match", "ordinary"} {
		body["text"] = text
		if got := d.plugin("invoke/moderation", body, 200); got["error"] != "" || got["data"].(object)["result"] != (text == "match") {
			t.Fatal(got)
		}
	}
}

func TestPluginLLM(t *testing.T) {
	var sent atomic.Int32
	daemon := mock.New(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		if c.Path != "dispatch/llm/invoke" {
			if !mock.Model(w, c) {
				t.Errorf("unexpected %s", c.Path)
			}
			return
		}
		sent.Add(1)
		data := c.Body["data"].(object)
		if data["credentials"].(object)["api_key"] != "open-test" || data["model_parameters"].(object)["temperature"] != 0.3 || data["stop"].([]any)[0] != "halt" || len(data["tools"].([]any)) != 1 || len(data["prompt_messages"].([]any)) != 2 {
			t.Error("incorrect model dispatch")
		}
		for i, part := range []string{`{"a":`, `1}`} {
			v := mock.Delta(i, []string{"hi", "!"}[i], "", nil)
			v["prompt_messages"] = data["prompt_messages"]
			delta := v["delta"].(object)
			fn := object{"name": "", "arguments": part}
			if i == 0 {
				v["system_fingerprint"] = "fp"
				fn["name"] = "calculate"
			} else {
				delta["finish_reason"] = "tool_calls"
				delta["usage"] = object{"prompt_tokens": 5, "completion_tokens": 2}
			}
			delta["message"].(object)["tool_calls"] = []object{{"id": "c", "type": "function", "function": fn}}
			mock.Send(w, v)
			if data["model_parameters"].(object)["broken"] == true {
				mock.Send(w, object{"private": "confidential"})
				return
			}
		}
	})
	d := isolated(t, pgtest.Open(t), daemon)
	d.env = append(d.env, "INNER_API_KEY_FOR_PLUGIN=gateway-key")
	d.start("api")
	d.Login()
	d.openModel()
	const route = "invoke/llm"
	params := object{"temperature": 0.3}
	body := object{"tenant_id": d.Tenant, "user_id": "caller", "provider": "demo", "model": "test-chat", "mode": "chat", "credentials": object{"api_key": "fake"}, "completion_params": params, "stop": []string{"halt"},
		"prompt_messages": []object{{"role": "system", "content": "confidential"}, {"role": "user", "content": []object{{"type": "text", "data": "go"}}}},
		"tools":           []object{{"name": "calculate", "description": "calc", "parameters": object{}}}}
	for _, stream := range []bool{true, false} {
		body["stream"] = stream
		events := d.pluginStream(route, body)
		raw, _ := json.Marshal(events)
		if strings.Contains(string(raw), "confidential") || strings.Contains(string(raw), "open-test") {
			t.Fatal("leak in model events")
		}
		if stream && len(events) != 2 || !stream && len(events) != 1 {
			t.Fatal(events)
		}
		first := events[0]["data"].(object)
		if first["system_fingerprint"] != "fp" || len(first["prompt_messages"].([]any)) != 0 {
			t.Fatal(first)
		}
		delta := events[len(events)-1]["data"].(object)["delta"].(object)
		usage := delta["usage"].(object)
		if usage["total_tokens"] != 7.0 || usage["total_price"] != "0.0" {
			t.Fatal(usage)
		}
		msg := delta["message"].(object)
		fn := msg["tool_calls"].([]any)[0].(object)["function"].(object)
		if stream {
			if delta["index"] != 1.0 || delta["finish_reason"] != "tool_calls" || fn["arguments"] != "1}" || msg["content"] != "!" {
				t.Fatal(delta)
			}
		} else if delta["index"] != 0.0 || delta["finish_reason"] != "" || fn["arguments"] != `{"a":1}` || msg["content"] != "hi!" {
			t.Fatal(delta)
		}
		params["broken"] = true
		events = d.pluginStream(route, body)
		last := events[len(events)-1]
		if last["data"] != nil || last["error"] != "Model invocation failed." || !stream && len(events) != 1 || stream && len(events) != 2 {
			t.Fatal(events)
		}
		delete(params, "broken")
	}
	for key, value := range (object{"mode": nil, "prompt_messages": []object{{"role": "unknown"}}, "stream": "bad", "stop": []int{1}, "tools": []object{{}}, "completion_params": nil}) {
		old := body[key]
		body[key] = value
		d.plugin(route, body, 400)
		body[key] = old
	}
	if sent.Load() != 4 {
		t.Fatal(sent.Load())
	}
}

func pluginStructuredDaemon(t *testing.T) *mock.Daemon {
	return mock.New(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		if c.Path != "dispatch/llm/invoke" {
			if !mock.Model(w, c) {
				t.Errorf("unexpected %s", c.Path)
			}
			return
		}
		data := c.Body["data"].(object)
		prompts := data["prompt_messages"].([]any)
		system := prompts[0].(object)["content"].(string)
		if len(prompts) != 2 || !strings.Contains(system, "answer") || !strings.HasSuffix(system, "\n\nfirst") || strings.Contains(system, "discarded") {
			t.Error("schema not merged with first system message")
		}
		mock.Send(w, mock.Delta(0, `<think>{"answer":"ignored"}</think>`, "", nil))
		if prompts[1].(object)["content"] == "no answer" {
			return
		}
		chunk := mock.Delta(1, "```json\n{\"answer\":\"蓝色\"}\n```", "stop", object{"total_tokens": 9})
		chunk["system_fingerprint"] = "demo"
		mock.Send(w, chunk)
	})
}

func structuredPluginInput() object {
	return object{"model": "test-chat", "provider": "demo", "mode": "chat", "model_type": "llm", "completion_params": object{},
		"prompt_messages":          []object{{"role": "system", "content": "first"}, {"role": "user", "content": "color"}, {"role": "system", "content": "discarded"}},
		"structured_output_schema": object{"type": "object", "properties": object{"answer": object{"type": "string"}}}}
}

func TestPluginLLMStructured(t *testing.T) {
	d := isolated(t, pgtest.Open(t), pluginStructuredDaemon(t))
	d.env = append(d.env, "INNER_API_KEY_FOR_PLUGIN=gateway-key")
	d.start("api")
	d.Login()
	d.openModel()
	const route = "invoke/llm/structured-output"
	for _, stream := range []bool{true, false} {
		body := structuredPluginInput()
		body["tenant_id"], body["user_id"], body["stream"] = d.Tenant, "caller", stream
		events := d.pluginStream(route, body)
		if stream && len(events) != 3 || !stream && len(events) != 1 {
			t.Fatal(events)
		}
		for _, e := range events[:len(events)-1] {
			v := e["data"].(object)
			if val, ok := v["structured_output"]; !ok || val != nil || len(v["prompt_messages"].([]any)) != 0 {
				t.Fatal(e)
			}
		}
		last := events[len(events)-1]["data"].(object)
		delta := last["delta"].(object)
		if last["structured_output"].(object)["answer"] != "蓝色" || last["system_fingerprint"] != "demo" || delta["index"] != 0.0 {
			t.Fatal(last)
		}
		if stream {
			if delta["usage"] != nil || delta["message"].(object)["content"] != "" || events[1]["data"].(object)["delta"].(object)["usage"].(object)["total_tokens"] != 9.0 {
				t.Fatal(events)
			}
		} else if delta["usage"].(object)["total_tokens"] != 9.0 {
			t.Fatal(last)
		}
		body["prompt_messages"].([]object)[1]["content"] = "no answer"
		events = d.pluginStream(route, body)
		if end := events[len(events)-1]; end["error"] == "" || end["data"] != nil {
			t.Fatal(events)
		}
		body["structured_output_schema"] = nil
		d.plugin(route, body, 400)
	}
}

func pluginSummaryDaemon(t *testing.T) *mock.Daemon {
	return mock.New(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		switch c.Path {
		case "dispatch/model/schema":
			mock.Send(w, object{"model_schema": object{"model": "test-chat", "model_type": "llm", "model_properties": object{"context_size": 20}}})
		case "dispatch/llm/num_tokens", "dispatch/llm/invoke":
			data := c.Body["data"].(object)
			messages := data["prompt_messages"].([]any)
			text := messages[len(messages)-1].(object)["content"].(string)
			if len(messages) > 1 && !strings.HasSuffix(messages[0].(object)["content"].(string), "\n\nHere is the extra instruction you need to follow:\n<extra_instruction>\nsummarize\n</extra_instruction>\n") {
				t.Error("missing summary instruction")
			}
			if c.Path == "dispatch/llm/num_tokens" {
				mock.Send(w, object{"num_tokens": utf8.RuneCountInString(text) + 2*(len(messages)-1)})
				return
			}
			if data["model"] != "test-chat" || data["model_parameters"].(object)["temperature"] != 0.8 || data["stream"] != false || len(messages) != 2 {
				t.Error("summary dispatch")
			}
			if strings.HasPrefix(text, "fail") {
				mock.Send(w, object{"error": "private"})
				return
			}
			mock.Send(w, mock.Delta(0, "简", "stop", object{"completion_tokens": 1, "total_price": "0.002", "currency": "CNY"}))
		default:
			if !mock.Model(w, c) {
				t.Errorf("unexpected %s", c.Path)
			}
		}
	})
}

func TestPluginSummary(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, pluginSummaryDaemon(t))
	d.env = append(d.env, "INNER_API_KEY_FOR_PLUGIN=gateway-key")
	d.start("api")
	d.Login()
	d.openModel()
	const route = "invoke/summary"
	body := object{"tenant_id": d.Tenant, "user_id": "tester", "provider": "other", "instruction": "summarize"}
	for text, want := range map[string]string{"短文\n": "短文\n", strings.Repeat("文", 24): "简\n简\n简"} {
		body["text"] = text
		got := d.plugin(route, body, 200)
		if got["error"] != "" || got["data"].(object)["summary"] != want {
			t.Fatal(got)
		}
	}
	body["text"] = "failabcdefgh"
	if got := d.plugin(route, body, 200); got["error"] != "Model invocation failed." || got["data"] != nil {
		t.Fatal(got)
	}
	delete(body, "instruction")
	d.plugin(route, body, 400)
	var ok bool
	err := db.QueryRow(t.Context(), `SELECT count(*)=4 AND count(*) FILTER(WHERE model_response='简' AND answer_tokens=1 AND total_price=0.002 AND currency='CNY')=3
 AND count(*) FILTER(WHERE model_response='' AND answer_tokens=0)=1
 FROM tool_model_invokes i JOIN end_users u ON i.tenant_id=u.tenant_id AND i.user_id=u.id
 WHERE i.tenant_id=$1 AND u.session_id='tester' AND i.tool_type='plugin' AND i.tool_name='plugin'`, d.Tenant).Scan(&ok)
	if err != nil || !ok {
		t.Fatal(err, ok)
	}
}
