package workflow_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/adapter"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

func TestSandboxAndHTTPNodes(t *testing.T) {
	var sandboxCalls, other atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/sandbox/run" || r.Header.Get("X-Api-Key") != "configured" {
			other.Add(1)
			w.WriteHeader(403)
			return
		}
		sandboxCalls.Add(1)
		body := fmt.Sprintf(`<<RESULT>>{"url":"http://%s/private"}<<RESULT>>`, r.Host)
		_ = json.NewEncoder(w).Encode(engine.Fields{"code": 0, "message": "ok", "data": engine.Fields{"stdout": body}})
	}))
	defer server.Close()
	client, err := adapter.NewSandbox(server.URL, "configured", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	p, err := workflow.Compiler().Compile([]byte(`{"nodes":[
 {"id":"s","data":{"type":"start"}},
 {"id":"compute","data":{"type":"code","variables":[],"code_language":"python3","code":"def main(): pass","outputs":{"url":{"type":"string"}}}},
 {"id":"request","data":{"type":"http-request","method":"GET","url":"{{#compute.url#}}","authorization":{"type":"no-auth"},"headers":"","params":"","error_strategy":"default-value","default_value":[{"key":"body","type":"string","value":"blocked"}]}},
 {"id":"end","data":{"type":"end","outputs":[{"variable":"body","value_selector":["request","body"]}]}}
 ],"edges":[{"source":"s","target":"compute"},{"source":"compute","target":"request"},{"source":"request","target":"end"}]}`), "")
	if err != nil {
		t.Fatal(err)
	}
	run := engine.Engine{Registry: engine.Registry{
		{Type: "start", Version: "1"}:        nodes.Start,
		{Type: "end", Version: "1"}:          nodes.End,
		{Type: "code", Version: "1"}:         nodes.Code(client, nodes.DefaultCodeLimits()),
		{Type: "http-request", Version: "1"}: nodes.HTTPRequest(nodes.HTTPOptions{}),
	}}
	var diagnostic string
	out, err := run.Run(t.Context(), p, nil, func(_ context.Context, e engine.Event) error {
		if e.Kind == engine.NodeRunException {
			diagnostic = e.Error
		}
		return nil
	})
	if err != nil || out.Status != engine.PartialSucceeded || out.Outputs["body"] != "blocked" || sandboxCalls.Load() != 1 || other.Load() != 0 || !strings.Contains(diagnostic, "public HTTP") {
		t.Fatal(err, out, diagnostic, sandboxCalls.Load(), other.Load())
	}
}
