package conversation_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

// Exercise the real HTTP client, app session allocator, service policy,
// PostgreSQL queue, snapshot, receipts and usage observation.
func TestAgentCallWorkerLifecycle(t *testing.T) {
	h := newHost(t, greeting)
	h.credentials()
	c := h.parentClient()
	h.exec("UPDATE agents SET name='Parent researcher' WHERE id=$1", c.target)
	nested := h.callTarget(agentSoul)
	h.exec("UPDATE agent_config_snapshots SET config_snapshot=$2 WHERE agent_id=$1", c.target, parentConfig(nested, false))
	var creates atomic.Int32
	h.callServer(&creates, nested)
	worker, err := c.s.Workflows.CallWorker()
	if err != nil {
		t.Fatal(err)
	}
	first := c.start("first")
	if first["kind"] != "accepted" {
		t.Fatal(first)
	}
	accepted := first
	for i := 1; i <= 2; i++ {
		id := accepted["call_id"].(string)
		for range 2 {
			if err = worker.RunOnce(t.Context(), id); err != nil {
				t.Fatal(err)
			}
		}
		view := c.op("query", obj{"call_id": id})
		if view["status"] != "succeeded" || view["output"] != "完成" || view["context_id"] != first["context_id"] {
			t.Fatal(view)
		}
		if h.count("agent_call_execution_usage") != i || h.count("agent_call_parent_runs WHERE parent_call_id IS NOT NULL AND native_run_id IS NOT NULL AND closed_at IS NOT NULL") != i || int(creates.Load()) != i {
			t.Fatal("child not settled exactly once", i, creates.Load())
		}
		if i == 1 {
			accepted = c.op("continue", obj{"target_id": c.target, "target_kind": "dify", "previous_call_id": id, "input": "继续", "idempotency_key": "next"})
			if accepted["kind"] != "accepted" {
				t.Fatal(accepted)
			}
		}
	}
}

func (h *host) callServer(creates *atomic.Int32, nested string) {
	t := h.t
	h.connectAgent(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/runs":
			var req run.AgentRunRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
				w.WriteHeader(400)
				return
			}
			count := creates.Add(1)
			if count == 1 && req.Snapshot != nil || count == 2 && req.Snapshot == nil {
				t.Error("missing or unexpected continuation history")
			}
			if nested != "" {
				layer := agentLayer(req, "agent_call")
				if cards, ok := layer["candidates"].([]any); !ok || len(cards) != 1 || cards[0].(obj)["target_id"] != nested {
					t.Error("missing nested authorization")
				}
			}
			child := agentLayer(req, "agent_call_child")
			prefix := "agent-call-native:"
			if nested == "" {
				prefix = "agent-call-temporary:"
			}
			if child["dispatch_token"] == nil || req.Key != prefix+child["call_id"].(string) {
				t.Error("wrong child association")
			}
			_ = json.NewEncoder(w).Encode(run.AgentRun{ID: strings.ReplaceAll(uuid.NewString(), "-", ""), Status: "running"})
		case strings.HasSuffix(r.URL.Path, "/events"):
			native := strings.Split(r.URL.Path, "/")[2]
			event := obj{"id": "1-1", "run_id": native, "type": "run_succeeded", "data": obj{"output": "完成", "session_snapshot": obj{"schema_version": 2, "layers": obj{"history": obj{"content": "private"}}}, "usage": obj{"prompt_tokens": 4, "completion_tokens": 3, "total_tokens": 7}}}
			_ = json.NewEncoder(w).Encode(obj{"run_id": native, "events": []obj{event}, "next_cursor": "1-1"})
		default:
			t.Error(r.URL)
			w.WriteHeader(404)
		}
	})
}

func TestTemporaryAgentWorker(t *testing.T) {
	h := newHost(t, greeting)
	h.credentials()
	var creates atomic.Int32
	h.callServer(&creates, "")
	c := h.temporaryClient(agentSoul)
	before := h.count("messages")
	worker, err := c.s.Workflows.CallWorker()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	stopped := make(chan error, 2)
	for range 2 {
		go func() { stopped <- worker.Run(ctx, 2, nil) }()
	}
	defer func() {
		cancel()
		for range 2 {
			if err := <-stopped; !errors.Is(err, context.Canceled) {
				t.Error(err)
			}
		}
	}()
	task := obj{"target_kind": "temporary", "target_id": c.target, "input": "查资料", "idempotency_key": "one"}
	var session any
	for i, action := range []string{"start", "continue"} {
		accepted := c.op(action, task)
		if accepted["kind"] != "accepted" {
			t.Fatal(accepted)
		}
		id := accepted["call_id"].(string)
		if i == 0 {
			session = accepted["context_id"]
		}
		limit := time.Now().Add(6 * time.Second)
		for {
			view := c.op("query", obj{"call_id": id})
			if view["status"] == "succeeded" {
				if view["output"] != "完成" || view["context_id"] != session {
					t.Fatal(view)
				}
				break
			}
			if time.Now().After(limit) {
				t.Fatal(view)
			}
			time.Sleep(25 * time.Millisecond)
		}
		task["previous_call_id"] = id
		task["idempotency_key"] = "two"
	}
	if creates.Load() != 2 || h.count("messages") != before || h.count("agent_call_execution_usage") != 2 {
		t.Fatal("temporary dispatch lost, duplicated, or leaked to message history", creates.Load())
	}
}
