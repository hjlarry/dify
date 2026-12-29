package adapter

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

func TestBundledCodeTool(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var req sandboxRequest
		if r.URL.Path != "/v1/sandbox/run" || r.Header.Get("X-Api-Key") != "local-key" || json.NewDecoder(r.Body).Decode(&req) != nil || !req.Network || req.Preload != "" {
			t.Error("bad sandbox request")
		}
		switch req.Code {
		case "print('example')":
			if req.Language != "python3" {
				t.Error(req)
			}
		case "console.log('example')":
			if req.Language != "nodejs" {
				t.Error(req)
			}
		case "invalid":
			_, _ = w.Write([]byte(`{"code":0,"data":{"error":"invalid syntax"}}`))
			return
		case "interrupted":
			w.WriteHeader(502)
			return
		default:
			t.Error(req)
		}
		_ = json.NewEncoder(w).Encode(engine.Fields{"code": 0, "data": engine.Fields{"stdout": "<<RESULT>>\nexample\n"}})
	}))
	defer server.Close()
	tools := localTools()
	sandbox, err := NewSandbox(server.URL, "local-key", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer sandbox.Close()
	tools.Sandbox = sandbox
	spec := nodes.ToolSpec{Provider: "builtin", ID: "code", Name: "simple_code"}
	binding, err := tools.Resolve(t.Context(), spec)
	if err != nil || !binding.Parameters["language"].Required || !binding.Parameters["code"].Required {
		t.Fatal(err, binding.Parameters)
	}
	for lang, code := range map[string]string{"python3": "print('example')", "javascript": "console.log('example')"} {
		var out string
		_, err = binding.Invoke(t.Context(), engine.Fields{"language": lang, "code": code}, func(m provider.ToolMessage) error { out += m.Message["text"].(string); return nil })
		if err != nil || out != "<<RESULT>>\nexample\n" {
			t.Fatal(err, out)
		}
	}
	for _, c := range []struct {
		language, code string
		uncertain      bool
	}{{"shell", "forbidden", false}, {"python3", "invalid", false}, {"javascript", "interrupted", true}} {
		_, err := binding.Invoke(t.Context(), engine.Fields{"language": c.language, "code": c.code}, nil)
		var node *engine.NodeError
		if !errors.As(err, &node) || node.Type != "ToolInvokeError" || node.Uncertain != c.uncertain {
			t.Error(c, err)
		}
	}
	if calls.Load() != 4 {
		t.Fatal(calls.Load())
	}
}
