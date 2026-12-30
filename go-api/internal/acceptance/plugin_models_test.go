package acceptance_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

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
			if texts, _ := data["texts"].([]any); len(texts) > 0 && texts[0] == "rate-limit" {
				http.Error(w, "internal details", 429)
				return
			}
			if docs, ok := data["documents"].([]any); ok {
				if _, ok := docs[0].(object)["file_id"]; ok {
					t.Error("null file id retained")
				}
			}
			mock.Send(w, object{"model": "actual", "embeddings": [][]float64{{0.1, 0.3}}, "usage": object{"tokens": 3, "total_tokens": 3, "currency": "USD", "latency": 0.03, "unit_price": 0.1, "price_unit": "0.001", "total_price": 0, "extra": "hidden"}, "extra": "hidden"})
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
