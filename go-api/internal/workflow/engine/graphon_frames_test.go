package engine_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

// Graphon 0.10 saves a live container as 'taken', but does not resolve
// outgoing edges until the suspended child commits. Its invocation ID
// differs from the execution ID in the response order.
func TestPythonLoopReplyCheckpoint(t *testing.T) {
	p := plan(t, `{"nodes":[
 {"id":"s","data":{"type":"start"}},
 {"id":"loop","data":{"type":"loop","loop_count":1,"start_node_id":"open"}},
 {"id":"open","parentId":"loop","data":{"type":"loop-start"}},
 {"id":"ask","parentId":"loop","data":{"type":"human-input"}},
 {"id":"inner","parentId":"loop","data":{"type":"answer","answer":"inside"}},
 {"id":"outer","data":{"type":"answer","answer":"!"}}
 ],"edges":[{"id":"a","source":"s","target":"loop"},{"id":"b","source":"open","target":"ask"},{"id":"c","source":"ask","sourceHandle":"yes","target":"inner"},{"id":"d","source":"loop","target":"outer"}]}`)
	type obj = engine.Fields
	encode := func(v any) string {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	pool := obj{"node_ids": p.Namespaces(), "variable_dictionary": obj{}}
	frame := "invocation:loop:0"
	graph := obj{"version": "2.0", "workflow_id": "wf", "started": true, "completed": false, "aborted": false, "paused": true, "pause_reasons": []obj{{"TYPE": "hitl_required", "node_id": "ask", "node_title": "Review", "session_id": "form"}}, "node_executions": []obj{{"frame_id": frame, "node_id": "ask", "execution_id": "form"}}}
	runtime := obj{
		"version": "3.0", "start_at": 22, "node_run_steps": 2, "variable_pool": pool, "outputs": obj{}, "llm_usage": obj{},
		"graph_node_states": obj{"s": "taken", "loop": "taken", "outer": "unknown"}, "graph_edge_states": obj{"a": "taken", "d": "unknown"},
		"graph_execution": encode(graph), "ready_queue": encode(obj{"version": "2.0", "items": []obj{}}),
		"deferred_ready_tasks": encode(obj{"version": "2.0", "items": []obj{{"kind": "start", "frame_id": frame, "node_id": "ask"}}}),
		"container_runs":       []obj{{"kind": "loop", "invocation_id": "invocation", "frame_id": "root", "node_id": "loop", "root_node_id": "open", "loop_count": 1, "completed_count": 0, "inputs": obj{"loop_count": obj{"value_type": "integer", "value": 1}}}},
		"container_frames": []obj{{"kind": "loop", "parent_invocation_id": "invocation", "frame_id": frame, "root_node_id": "open", "index": 0, "runtime_data": obj{
			"variable_pool": pool, "outputs": obj{}, "llm_usage": obj{}, "node_run_steps": 2, "graph_node_states": obj{"open": "taken", "ask": "unknown", "inner": "unknown"}, "graph_edge_states": obj{"b": "taken", "c": "unknown"},
		}}},
	}
	order := obj{"container_key": []string{"root", "execution"}, "invocation_id": "invocation", "frames": obj{"0": obj{"frame_id": frame, "entries": []obj{}}}}
	filter := obj{"type": "ResponseStreamFilter", "version": "4.0", "started": true, "frames": obj{
		"root": obj{"response_nodes": []string{"outer"}, "taken_edges": []string{"a"}},
		frame:  obj{"response_nodes": []string{"inner"}, "taken_edges": []string{"b"}},
	}, "order": obj{"frame_id": "root", "entries": []obj{order}}}
	snapshot := engine.GraphonSnapshot{RunID: "test", Runtime: []byte(encode(runtime)), Filter: []byte(encode(filter))}
	data, err := engine.ImportGraphon(p, snapshot)
	if err != nil {
		t.Fatal(err)
	}
	var text strings.Builder
	e := engine.Engine{Visible: func(_ context.Context, ev engine.Event) error { text.WriteString(ev.Chunk.Text); return nil }, Registry: engine.Registry{
		key("answer"): nodes.Answer,
		key("human-input"): func(_ context.Context, in engine.Invocation, _ engine.Emit) (engine.Result, error) {
			if in.ID != "form" || in.SessionID != in.ID || in.FrameID != frame {
				return engine.Result{}, errors.New("wrong approval")
			}
			return engine.Result{Handle: "yes"}, nil
		},
	}}
	out, err := e.Resume(t.Context(), p, data, nil)
	if err != nil || out.Steps != 3 || out.Status != engine.Succeeded || text.String() != "inside!" || out.Outputs["answer"] != "inside!" {
		t.Fatal(err, out, text.String())
	}
	order["invocation_id"] = "other"
	snapshot.Filter = []byte(encode(filter))
	if _, err := engine.ImportGraphon(p, snapshot); !errors.Is(err, engine.ErrCheckpoint) {
		t.Fatal("foreign reply accepted")
	}
}
