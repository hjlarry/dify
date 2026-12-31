package conversation_test

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

// Only the external Agent and plugin processes are fixtures. Use the running
// HTTP turn's own context for every callback, including delegation and ACK.
func TestAgentModeAndCallbacks(t *testing.T) {
	h := toolHost(t, lookupMedia)
	target := h.callTarget(agentSoul)
	config := withNativeTools(parentConfig(target, false), "builtin")
	id, version := h.nativeApp(config)
	h.publishAgent(id, version, 1)
	root, native := uuid.NewString(), uuid.NewString()
	started := make(chan run.AgentRunRequest, 1)
	finish := make(chan obj, 1)
	var children atomic.Int32
	h.connectAgent(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/runs":
			var request run.AgentRunRequest
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Error(err)
				w.WriteHeader(400)
				return
			}
			rid := root
			if layer := agentLayer(request, "agent_call_child"); layer != nil {
				rid = native
				children.Add(1)
				if layer["dispatch_token"] == nil || request.Metadata["agent_id"] != target {
					t.Error("missing child dispatch identity")
				}
			} else {
				started <- request
			}
			_ = json.NewEncoder(w).Encode(run.AgentRun{ID: rid, Status: "running"})
		case "/runs/" + root + "/events/sse":
			agentEvent(w, root, "1", "pydantic_ai_event", "", obj{"event_kind": "function_tool_call", "part": obj{"part_kind": "tool-call", "tool_call_id": "lookup", "tool_name": "lookup", "args": obj{"query": "ok"}}})
			select {
			case result := <-finish:
				agentEvent(w, root, "2", "pydantic_ai_event", "", obj{"event_kind": "function_tool_result", "part": obj{"part_kind": "tool-return", "tool_name": "lookup", "tool_call_id": "lookup", "content": "查到了"}})
				agentEvent(w, root, "3", "run_succeeded", "", result)
			case <-r.Context().Done():
			}
		case "/runs/" + native + "/events":
			event := obj{"id": "1-1", "run_id": native, "type": "run_succeeded", "data": obj{"output": "已核对", "session_snapshot": obj{"schema_version": 2, "layers": obj{}}, "usage": obj{"prompt_tokens": 4, "completion_tokens": 3, "total_tokens": 7}}}
			_ = json.NewEncoder(w).Encode(obj{"run_id": native, "events": []obj{event}, "next_cursor": "1-1"})
		default:
			t.Error(r.URL)
			w.WriteHeader(404)
		}
	})
	body := chatBody()
	body["response_mode"] = "blocking"
	h.json("POST", chatPath, body, 400)
	if h.count("messages") != 0 {
		t.Fatal("blocking allocated a message")
	}
	delete(body, "response_mode")
	response := h.request("POST", chatPath, body, 200)
	defer func() { _ = response.Body.Close() }()
	if !strings.HasPrefix(response.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatal("omitted mode must stream")
	}
	var request run.AgentRunRequest
	select {
	case request = <-started:
	default:
		t.Fatal("missing parent request")
	}
	var caller domain.AgentCaller
	raw, _ := json.Marshal(agentLayer(request, "execution_context"))
	if err := json.Unmarshal(raw, &caller); err != nil || caller.Agent != id || caller.Snapshot != version || caller.Conversation == "" {
		t.Fatal("incorrect published context", err)
	}
	wf := h.s.Workflows
	token, _ := agentLayer(request, "agent_call")["capability"].(string)
	parent, err := wf.OpenCalls(t.Context(), token, root)
	if err != nil || request.Key != parent.Message {
		t.Fatal("parent not bound", err)
	}
	c := parentClient{host: h, owner: parent, native: root, capability: token, target: target}
	model := agentModelRequest(caller)
	model.Caller.AgentRun, model.Caller.Invocation = root, root+":1"
	stream := frames(t, h.inner(modelPath, "test-inner", model, 200))
	usage := stream[len(stream)-1]["data"].(obj)["delta"].(obj)["usage"].(obj)
	if usage["total_tokens"] != float64(7) {
		t.Fatal("model usage missing")
	}
	var tool domain.AgentToolRequest
	tool.Caller.AgentCaller = caller
	tool.Caller.Authority = &run.FileAuthority{Native: root, Capability: token}
	tool.Tool.ID, tool.Tool.Provider, tool.Tool.Name = "demo", "builtin", "lookup"
	tool.Tool.Runtime, tool.Tool.Parameters = obj{"fixed": "server"}, obj{"query": "ok"}
	var observation obj
	if err = json.Unmarshal(h.inner(agentToolPath, "test-inner", tool, 200), &observation); err != nil {
		t.Fatal(err)
	}
	fid := observation["messages"].([]any)[2].(obj)["meta"].(obj)["tool_file_id"].(string)
	auth := obj{"capability": token, "run_id": root}
	file := c.downloadTicket(auth, engine.FileReference(fid), 200)
	h.readTicket(file["download_uri"].(string), "abc")

	accepted := c.start("one")
	if accepted["kind"] != "accepted" || c.start("one")["call_id"] != accepted["call_id"] {
		t.Fatal("duplicate dispatch")
	}
	call := accepted["call_id"].(string)
	worker, err := wf.CallWorker()
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err = worker.RunOnce(t.Context(), call); err != nil {
			t.Fatal(err)
		}
	}
	result := c.op("wait", obj{"call_id": call})
	if result["kind"] != "terminal" || result["result"].(obj)["output_data"] != "已核对" || result["delivery_token"] == nil || children.Load() != 1 {
		t.Fatal("child not settled exactly once", result["kind"], children.Load())
	}
	receipt := obj{"call_id": call, "delivery_token": result["delivery_token"]}
	finish <- obj{"output": "已核对", "usage": usage, "session_snapshot": obj{"schema_version": 2, "layers": obj{"agent_call": obj{"run_id": root, "receipts": []obj{receipt}}}}}
	events, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	rows := frames(t, events)
	last := rows[len(rows)-1]
	if last["event"] != "message_end" || last["message_id"] != request.Key || last["conversation_id"] != caller.Conversation || h.count("agent_calls WHERE delivery_consumed_at IS NOT NULL") != 1 || h.count("agent_call_execution_usage") != 1 || h.count("go_message_tasks") != 0 {
		t.Fatal("incomplete turn", last["event"], len(rows))
	}
	page := h.json("GET", "/v1/messages?user=visitor&conversation_id="+caller.Conversation, nil, 200)
	item := page["data"].([]any)[0].(obj)
	if item["answer"] != "已核对" || len(item["agent_thoughts"].([]any)) != 1 {
		t.Fatal("incomplete history")
	}
	history, _ := json.Marshal(page)
	for _, secret := range []string{token, result["delivery_token"].(string), "private prompt", "ticket="} {
		if strings.Contains(string(history), secret) || strings.Contains(string(events), secret) {
			t.Fatal("internal Agent state in public response")
		}
	}
	h.inner(modelPath, "test-inner", model, 403)
	h.inner(agentToolPath, "test-inner", tool, 403)
	if h.count("tool_files") != 1 {
		t.Fatal("late callback created more files")
	}
}
