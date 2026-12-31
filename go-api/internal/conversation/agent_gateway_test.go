package conversation_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
	"github.com/langgenius/dify/go-api/internal/workflow"
)

func (h *host) inner(path, key string, payload any, want int) []byte {
	h.t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		h.t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(h.t.Context(), "POST", h.c.URL+"/inner/api/"+path, bytes.NewReader(raw))
	if err != nil {
		h.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("X-Inner-Api-Key", key)
	}
	resp, err := h.c.Client.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != want {
		h.t.Fatalf("%s got %d want %d: %.512s %v", path, resp.StatusCode, want, data, err)
	}
	if path == modelPath && want == 200 && (!strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") || resp.Header.Get("X-Accel-Buffering") != "no") {
		h.t.Fatal(resp.Header)
	}
	return data
}

const modelPath = "agent/llm/invoke"

func agentModelRequest(c domain.AgentCaller) domain.AgentModelRequest {
	var r domain.AgentModelRequest
	if c.Kind == "" {
		c.Kind = "snapshot"
	}
	r.Caller = domain.AgentModelCaller{AgentCaller: c, ModeName: c.Mode(), Invocation: "run-1:1", AgentRun: "run-1", Index: 1, Trace: "trace"}
	r.Target.Provider, r.Target.Model = mock.Provider, "test-chat"
	r.Target.Messages = []obj{{"role": "assistant", "content": "你好", "opaque": obj{"trace": "retained"}}}
	r.Target.Parameters = obj{"temperature": 0.3}
	return r
}

func TestAgentModelGateway(t *testing.T) {
	for _, node := range []bool{false, true} {
		name := "app"
		if node {
			name = "workflow"
		}
		t.Run(name, func(t *testing.T) {
			invoked := make(chan obj, 4)
			h := pluginHost(t, greeting, func(w http.ResponseWriter, c mock.Call) bool {
				if c.Path == "dispatch/llm/invoke" {
					invoked <- c.Body["data"].(obj)
				}
				return false
			})
			h.credentials()
			start := h.callbackTurn
			if node {
				start = h.callbackNode
			}
			turn, c := start(agentSoul)
			req := agentModelRequest(c)
			for _, key := range []string{"", "wrong", mock.Key} {
				if raw := h.inner(modelPath, key, req, 404); !strings.Contains(string(raw), "Endpoint not found") {
					t.Fatal(string(raw))
				}
			}
			for _, tc := range []struct {
				status int
				code   string
				change func(*domain.AgentModelRequest)
			}{
				{400, "invalid_request", func(r *domain.AgentModelRequest) { r.Caller.Index = 0 }},
				{400, "invalid_request", func(r *domain.AgentModelRequest) { r.Caller.Kind = "draft" }},
				{403, "app_tenant_mismatch", func(r *domain.AgentModelRequest) { r.Caller.Tenant = uuid.NewString() }},
				{403, "permission_denied", func(r *domain.AgentModelRequest) { r.Caller.User = uuid.NewString() }},
				{404, "model_not_found", func(r *domain.AgentModelRequest) { r.Target.Model = "other" }},
				{400, "invalid_model_request", func(r *domain.AgentModelRequest) {
					r.Target.Messages = []obj{{"content": []any{obj{"url": "dify-file://tool_file/bad"}}}}
				}},
			} {
				bad := req
				tc.change(&bad)
				if b := h.inner(modelPath, "test-inner", bad, tc.status); !strings.Contains(string(b), tc.code) {
					t.Fatal(string(b))
				}
			}
			if len(invoked) > 0 {
				t.Fatal("unexpected invocation")
			}
			prepared, err := h.s.PrepareAgentModel(t.Context(), req)
			if err != nil || prepared.App != turn.App || prepared.User != turn.User || prepared.Message != turn.Message || prepared.Metering["call_index"] != "1" || prepared.Metering["agent_run_id"] != "run-1" || node && (prepared.CreatedBy != "agent_node" || prepared.AppType != "chatflow") || !node && (prepared.CreatedBy != "app" || prepared.AppType != "agent_v2") {
				t.Fatal(err, prepared.Metering, prepared.CreatedBy, prepared.AppType)
			}
			b := h.inner(modelPath, "test-inner", req, 200)
			events := frames(t, b)
			if len(events) != 2 || events[0]["code"] != float64(0) || events[1]["data"].(obj)["delta"].(obj)["usage"].(obj)["total_tokens"] != float64(7) || strings.Contains(string(b), "prompt_messages") {
				t.Fatal(string(b))
			}
			usage := events[1]["data"].(obj)["delta"].(obj)["usage"].(obj)
			for _, key := range []string{"prompt_price_unit", "prompt_unit_price", "prompt_price", "completion_price_unit", "completion_unit_price", "completion_price", "total_price", "currency", "latency"} {
				if usage[key] == nil {
					t.Fatalf("missing agent usage property %s", key)
				}
			}
			data := <-invoked
			if data["stream"] != true || data["prompt_messages"].([]any)[0].(obj)["opaque"].(obj)["trace"] != "retained" {
				t.Fatal(data["stream"])
			}
		})
	}
}

type blockedAgentModel struct {
	workflow.Plugins
	err error
}

func (b blockedAgentModel) InvokeLLM(context.Context, provider.LLMRequest, func(provider.Chunk) error) error {
	return b.err
}

func TestAgentStreamQuotaAndFailures(t *testing.T) {
	h := newHost(t, greeting)
	h.credentials()
	_, c := h.callbackTurn(agentSoul)
	client := h.s.Workflows.Client
	for _, tc := range []struct {
		err  error
		code float64
		kind string
	}{
		{commercial.ErrQuotaExceeded, -429, "AgentLLMQuotaExceededError"},
		{&provider.PluginError{Kind: "InvokeRateLimitError"}, -500, "InvokeRateLimitError"},
		{&provider.PluginError{Kind: "private data"}, -500, "AgentLLMInvocationError"},
	} {
		h.s.Workflows.Client = blockedAgentModel{client, tc.err}
		raw := h.inner(modelPath, "test-inner", agentModelRequest(c), 200)
		ev := frames(t, raw)[0]
		var msg obj
		if ev["code"] != tc.code || ev["data"] != nil || json.Unmarshal([]byte(ev["message"].(string)), &msg) != nil || msg["error_type"] != tc.kind || strings.Contains(string(raw), "private") {
			t.Fatal(ev)
		}
	}
}
