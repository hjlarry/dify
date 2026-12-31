package conversation_test

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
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
	closeClient, err := h.s.Workflows.ConnectAgent(server.URL, "agent-test", 4*time.Second, 5*time.Second, 1)
	if err != nil {
		h.t.Fatal(err)
	}
	h.t.Cleanup(closeClient)
}

func agentEvent(w http.ResponseWriter, runID, id, kind, text string, data obj) {
	w.Header().Set("Content-Type", "text/event-stream")
	b, _ := json.Marshal(run.AgentEvent{ID: id, Run: runID, Type: kind, Delta: text, Data: data})
	_, _ = fmt.Fprintf(w, "id: %s\nevent: %s\ndata: %s\n\n", id, kind, b)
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

// spec: agent-v2-conversation-runtime/explain-stopped-executions-in-history
func TestNativeAgentStop(t *testing.T) {
	for _, tc := range []struct{ kind, status string }{{"run_cancelled", "cancelled"}, {"run_failed", "failed"}, {"run_succeeded", "failed"}, {"unavailable", "running"}} {
		t.Run(tc.kind, func(t *testing.T) {
			h := newHost(t, greeting)
			h.credentials()
			id, v := h.nativeApp(agentSoul)
			h.publishAgent(id, v, 1)
			h.enableAgentTrace()
			var cancelled atomic.Int32
			h.connectAgent(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/runs":
					_ = json.NewEncoder(w).Encode(run.AgentRun{ID: "native", Status: "running"})
				case "/runs/native/events/sse":
					if r.URL.Query().Get("after") == "0-0" {
						agentEvent(w, "native", "1", "pydantic_ai_event", "", obj{"event_kind": "function_tool_call", "part": obj{"part_kind": "tool-call", "tool_call_id": "x", "tool_name": "echo", "args": obj{}}})
						select {
						case <-r.Context().Done():
						case <-time.After(6 * time.Second):
							t.Error("backend not interrupted")
						}
						return
					}
					if r.URL.Query().Get("after") != "1" || cancelled.Load() != 1 {
						t.Error(r.URL)
					}
					agentEvent(w, "native", "2", tc.kind, "", obj{"output": "done", "error": "private", "usage": obj{"prompt_tokens": 6, "completion_tokens": 2, "total_tokens": 8, "latency": 0.25, "total_price": "0.12"}, "session_snapshot": obj{"schema_version": 2, "layers": obj{"state": "private"}}})
				case "/runs/native/cancel":
					cancelled.Add(1)
					if tc.kind == "unavailable" {
						w.WriteHeader(503)
						return
					}
					_ = json.NewEncoder(w).Encode(run.AgentRun{ID: "native", Status: "cancelled"})
				default:
					t.Error(r.URL)
					w.WriteHeader(404)
				}
			})
			resp := h.request("POST", chatPath, chatBody(), 200)
			defer func() { _ = resp.Body.Close() }()
			reader := bufio.NewReader(resp.Body)
			line, err := reader.ReadBytes('\n')
			if err != nil {
				t.Fatal(err)
			}
			item := frames(t, line)[0]
			h.json("POST", chatPath+"/"+item["task_id"].(string)+"/stop", obj{"user": "visitor"}, 200)
			rest, err := io.ReadAll(reader)
			if err != nil {
				t.Fatal(err)
			}
			if ev := frames(t, rest); len(ev) != 1 || ev[0]["event"] != "message_end" || strings.Contains(string(rest), "private") || strings.Contains(string(rest), "agent_stop") || cancelled.Load() != 1 || h.count("go_message_tasks") != 0 {
				t.Fatal(string(rest), cancelled.Load())
			}
			var requested, confirmed bool
			var tokens int
			var state, status string
			var cost, delay float64
			err = h.c.Storage.PG.QueryRow(t.Context(), `SELECT m.message_metadata::jsonb @> '{"agent_stop_requested":true}',m.message_metadata::jsonb @> '{"agent_stop_confirmed":true}',
 m.message_tokens+m.answer_tokens,m.total_price,m.provider_response_latency,coalesce(b.session_snapshot::jsonb #>> '{layers,state}',''),th.tool_meta_str::jsonb #>> '{agent_v2_tool_activity,status}'
 FROM messages m JOIN conversations c ON c.id=m.conversation_id JOIN agent_workspace_bindings b ON b.id=c.agent_workspace_binding_id JOIN message_agent_thoughts th ON th.message_id=m.id WHERE m.id=$1`, item["message_id"]).Scan(&requested, &confirmed, &tokens, &cost, &delay, &state, &status)
			if err != nil || !requested || confirmed != (tc.kind == "run_cancelled") || tc.status != status || tc.kind != "unavailable" && (tokens != 8 || cost != 0.12 || delay != 0.25 || state != "private") {
				t.Fatal(err, requested, confirmed, tokens, cost, delay, state, status)
			}
			want := strings.TrimPrefix(tc.kind, "run_")
			if tc.kind == "unavailable" {
				want = ""
			}
			var outcome string
			err = h.c.Storage.PG.QueryRow(t.Context(), `SELECT coalesce(outer_trace::jsonb #>> '{spans,0,attributes,message_execution_state}','') FROM application_trace_runs WHERE source_id=$1`, item["message_id"]).Scan(&outcome)
			if err != nil || outcome != want {
				t.Fatal("trace outcome", outcome, want, err)
			}
		})
	}
}

func TestNativeAgentFailure(t *testing.T) {
	h := newHost(t, greeting)
	h.credentials()
	id, v := h.nativeApp(agentSoul)
	h.publishAgent(id, v, 1)
	var index atomic.Int32
	h.connectAgent(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/runs" {
			_ = json.NewEncoder(w).Encode(run.AgentRun{ID: "native", Status: "running"})
			return
		}
		if r.URL.Path != "/runs/native/events/sse" {
			t.Error(r.URL)
			w.WriteHeader(404)
			return
		}
		kind, data := "run_failed", obj{"reason": "InvokeRateLimitError", "error": "private"}
		switch index.Add(1) {
		case 2:
			data["error_type"] = "tool"
		case 3:
			kind = "run_cancelled"
		}
		agentEvent(w, "native", "1", kind, "", data)
	})
	for _, status := range []float64{429, 400, 400} {
		ev := h.stream(chatPath, chatBody())
		if len(ev) != 1 || ev[0]["event"] != "error" || ev[0]["status"] != status || strings.Contains(fmt.Sprint(ev), "private") {
			t.Fatal(ev)
		}
	}
	var n int
	if err := h.c.Storage.PG.QueryRow(t.Context(), `SELECT count(*) FROM messages WHERE status='error' AND error NOT LIKE '%private%' AND NOT message_metadata::jsonb ? 'agent_stop_confirmed'`).Scan(&n); err != nil || n != 3 || h.count("go_message_tasks") != 0 {
		t.Fatal(n, err)
	}
}

// spec: agent-v2-conversation-runtime/stream-a-terminal-answer-once
func TestNativeAgentTerminalAnswer(t *testing.T) {
	h := newHost(t, greeting)
	h.credentials()
	id, v := h.nativeApp(agentSoul)
	h.publishAgent(id, v, 1)
	cases := []struct {
		parts        []string
		answer, tail string
	}{
		{[]string{"391", " CHILD-OK"}, "391 CHILD-OK", ""},
		{[]string{"你好"}, "你好 Agent", " Agent"},
		{[]string{"中间过程。最终答案"}, "最终答案", ""},
		{[]string{"first"}, " continued", " continued"},
		{[]string{"ok", "ok"}, "okok", ""},
		{nil, "standalone", "standalone"},
	}
	var index atomic.Int32
	h.connectAgent(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/runs" {
			_ = json.NewEncoder(w).Encode(run.AgentRun{ID: uuid.NewString(), Status: "running"})
			return
		}
		if !strings.HasSuffix(r.URL.Path, "/events/sse") {
			t.Error(r.URL)
			w.WriteHeader(404)
			return
		}
		runID := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/runs/"), "/events/sse")
		tc := cases[index.Load()]
		for i, part := range tc.parts {
			kind := "part_delta"
			if i == 0 {
				kind = "part_start"
			}
			agentEvent(w, runID, fmt.Sprint(i+1), "pydantic_ai_event", part, obj{"event_kind": kind})
		}
		agentEvent(w, runID, "9", "run_succeeded", "", obj{"output": tc.answer, "usage": obj{"prompt_tokens": 7, "completion_tokens": 3, "total_tokens": 10},
			"session_snapshot": obj{"schema_version": 2, "layers": obj{"history": "result"}}})
	})
	for i, tc := range cases {
		index.Store(int32(i))
		events := h.stream(chatPath, chatBody())
		var live, tail strings.Builder
		var ends, messages int
		for _, ev := range events {
			switch ev["event"] {
			case "agent_message":
				live.WriteString(ev["answer"].(string))
			case "message":
				messages++
				tail.WriteString(ev["answer"].(string))
			case "message_end":
				ends++
			}
		}
		if len(events) == 0 || live.String() != strings.Join(tc.parts, "") || tail.String() != tc.tail || messages > 1 || (messages == 0) != (tc.tail == "") || ends != 1 {
			t.Fatalf("case %d: %v", i, events)
		}
		last := events[len(events)-1]
		if last["event"] != "message_end" || last["metadata"].(obj)["usage"].(obj)["total_tokens"] != float64(10) {
			t.Fatal(last)
		}
		page := h.json("GET", "/v1/messages?user=visitor&conversation_id="+last["conversation_id"].(string), nil, 200)
		rows := page["data"].([]any)
		// The EasyUI storage path strips the final text. The stream preserves spaces.
		if len(rows) != 1 || rows[0].(obj)["answer"] != strings.TrimSpace(tc.answer) {
			t.Fatal(i, rows)
		}
		var prompt, completion int
		err := h.c.Storage.PG.QueryRow(t.Context(), "SELECT message_tokens,answer_tokens FROM messages WHERE id=$1", last["message_id"]).Scan(&prompt, &completion)
		if err != nil || prompt != 7 || completion != 3 {
			t.Fatal(prompt, completion, err)
		}
	}
}
