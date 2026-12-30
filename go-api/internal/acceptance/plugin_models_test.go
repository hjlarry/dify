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
