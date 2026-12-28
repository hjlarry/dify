package conversation_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

const agentSoul = `{"model":{"plugin_id":"langgenius/demo","model_provider":"langgenius/demo/demo","model":"test-chat"},"prompt":{"system_prompt":"private prompt"},"app_variables":[{"name":"name","type":"text","required":true}],"app_features":{"opening_statement":"你好 {{name}}"}}`

func (h *host) connectAgent(handle http.HandlerFunc) {
	h.t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer agent-test" {
			h.t.Error("missing service auth")
			w.WriteHeader(403)
			return
		}
		if r.URL.Path == "/execution-bindings" {
			var request run.AllocateAgentBinding
			if json.NewDecoder(r.Body).Decode(&request) != nil || request.Tenant != h.c.Tenant || request.Agent == "" {
				h.t.Error("wrong binding")
			}
			_ = json.NewEncoder(w).Encode(run.AgentAllocation{BindingRef: "private-binding-" + request.Binding, WorkspaceRef: "private-work-" + request.Workspace})
			return
		}
		handle(w, r)
	}))
	h.t.Cleanup(server.Close)
	closeClient, err := h.s.Workflows.ConnectAgent(server.URL, "agent-test", 4*time.Second, 1)
	if err != nil {
		h.t.Fatal(err)
	}
	h.t.Cleanup(closeClient)
}

func agentEvent(w http.ResponseWriter, runID, id, kind, text string, data obj) {
	w.Header().Set("Content-Type", "text/event-stream")
	b, _ := json.Marshal(run.AgentEvent{ID: id, Run: runID, Type: kind, Delta: text, Data: data})
	fmt.Fprintf(w, "id: %s\nevent: %s\ndata: %s\n\n", id, kind, b)
	w.(http.Flusher).Flush()
}

func TestNativeAgentHTTP(t *testing.T) {
	h := newHost(t, greeting)
	h.credentials()
	id, v := h.nativeApp(agentSoul)
	b := chatBody()
	if r := h.json("POST", chatPath, b, 400); r["code"] != "agent_not_published" {
		t.Fatal(r)
	}
	h.publishAgent(id, v, 1)
	b["response_mode"] = "blocking"
	if r := h.json("POST", chatPath, b, 400); r["code"] != "bad_request" {
		t.Fatal(r)
	}
	delete(b, "response_mode")
	h.json("POST", chatPath, obj{"query": " ", "user": "visitor", "inputs": obj{}}, 400)
	if h.count("messages") != 0 {
		t.Fatal("invalid requests allocated messages")
	}
	var runs, reads atomic.Int32
	requests := make(chan run.AgentRunRequest, 3)
	runID := uuid.NewString()
	h.connectAgent(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/runs":
			var req run.AgentRunRequest
			if json.NewDecoder(r.Body).Decode(&req) != nil {
				t.Error("invalid request")
			}
			requests <- req
			runs.Add(1)
			_ = json.NewEncoder(w).Encode(run.AgentRun{ID: runID, Status: "running"})
		case "/runs/" + runID + "/events/sse":
			reads.Add(1)
			if runs.Load() == 1 {
				after := r.URL.Query().Get("after")
				if after == "0-0" {
					agentEvent(w, runID, "1", "run_started", "", obj{})
					agentEvent(w, runID, "2", "pydantic_ai_event", "", obj{"event_kind": "function_tool_call", "part": obj{"part_kind": "tool-call", "tool_call_id": "x", "tool_name": "lookup", "args": obj{"key": "value"}}})
					return
				}
				if after != "2" {
					t.Error("wrong cursor", after)
				}
				agentEvent(w, runID, "2", "pydantic_ai_event", "replayed", obj{"event_kind": "part_delta"})
				agentEvent(w, runID, "3", "pydantic_ai_event", "", obj{"event_kind": "function_tool_result", "part": obj{"part_kind": "tool-return", "tool_name": "lookup", "tool_call_id": "x", "content": "查到了", "metadata": obj{"internal": "private"}}})
				agentEvent(w, runID, "4", "pydantic_ai_event", "答", obj{"event_kind": "part_start"})
			}
			agentEvent(w, runID, "5", "run_succeeded", "", obj{"output": obj{"text": "答案", "other": "private"}, "usage": obj{"prompt_tokens": 10, "completion_tokens": 2, "total_tokens": 12, "total_price": "0.04"}, "session_snapshot": obj{"schema_version": 2, "layers": obj{"history": "private snapshot"}}})
		default:
			t.Error(r.URL)
			w.WriteHeader(404)
		}
	})
	events := h.stream(chatPath, b)
	if len(events) != 6 || events[0]["event"] != "agent_thought" || events[0]["tool_activity"].(obj)["status"] != "running" || events[0]["id"] != events[1]["id"] || events[1]["observation"] != "查到了" || events[3]["event"] != "agent_message" || events[3]["answer"] != "答" || events[4]["event"] != "message" || events[4]["answer"] != "案" || events[5]["metadata"].(obj)["usage"].(obj)["total_tokens"] != float64(12) || reads.Load() != 2 {
		t.Fatal(events)
	}
	first := <-requests
	conv := events[0]["conversation_id"].(string)
	if first.Key != events[0]["message_id"] || first.Metadata["agent_id"] != id || first.Metadata["conversation_id"] != conv || first.Snapshot != nil || first.Composition.Layers[2].Config["agent_mode"] != "agent_app" {
		t.Fatal(first)
	}
	page := h.json("GET", "/v1/messages?user=visitor&conversation_id="+conv, nil, 200)
	m := page["data"].([]any)[0].(obj)
	raw, _ := json.Marshal([]any{page, events})
	if strings.Contains(string(raw), "private") || strings.Contains(string(raw), "replayed") || m["answer"] != "答案" || len(m["agent_thoughts"].([]any)) != 1 {
		t.Fatal(string(raw))
	}
	b["conversation_id"], b["response_mode"] = conv, "streaming"
	events = h.stream(chatPath, b)
	if len(events) != 2 || events[0]["answer"] != "答案" {
		t.Fatal(events)
	}
	second := <-requests
	if second.Key == first.Key || second.Snapshot["layers"].(obj)["history"] != "private snapshot" || h.count("agent_workspace_bindings") != 1 || h.count("go_message_tasks") != 0 {
		t.Fatal(second)
	}
}
