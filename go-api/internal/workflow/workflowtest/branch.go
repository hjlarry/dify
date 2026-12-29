package workflowtest

import (
	"encoding/json"
	"os"
	"slices"
	"testing"

	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

// Branch loads the G00 skipped_answer case. The engine fixture populates
// start.query directly. Both public routes require its input declaration.
func Branch(t *testing.T) (string, engine.Fields) {
	t.Helper()
	var fixture struct {
		Case struct {
			Inputs   engine.Fields
			Workflow struct {
				Graph struct {
					Nodes []engine.Fields `json:"nodes"`
					Edges []engine.Fields `json:"edges"`
				}
			}
		}
	}
	data, err := os.ReadFile("../workflow/parity/testdata/graphon/skipped_answer.json")
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	graph := fixture.Case.Workflow.Graph
	for _, n := range graph.Nodes {
		if n["id"] == "start" {
			n["data"].(engine.Fields)["variables"] = []engine.Fields{{"label": "Query", "variable": "query", "type": "text-input", "required": true}}
		}
	}
	data, err = json.Marshal(graph)
	if err != nil {
		t.Fatal(err)
	}
	return string(data), fixture.Case.Inputs
}

// Graphon emits the eligible answer as soon as the edge is taken, before
// the success notification for the branch and before the answer node starts.
func CheckBranch(t *testing.T, frames []engine.Fields, chat bool) {
	t.Helper()
	chunk := "text_chunk"
	if chat {
		chunk = "message"
	}
	want := []string{"workflow_started", "node_started", "node_finished", "node_started", chunk, "node_finished", "node_started", "node_finished", "workflow_finished"}
	if chat {
		want = append(want, "message_end")
	}
	var kinds, ids []string
	for _, frame := range frames {
		kind := frame["event"].(string)
		kinds = append(kinds, kind)
		if frame["task_id"] == nil || frame["task_id"] != frames[0]["task_id"] {
			t.Fatal("task changed", frame)
		}
		switch kind {
		case "node_started", "node_finished":
			ids = append(ids, frame["data"].(engine.Fields)["node_id"].(string))
		case "message", "text_chunk":
			payload, key := frame, "answer"
			if kind == "text_chunk" {
				payload, key = frame["data"].(engine.Fields), "text"
			}
			if payload[key] != "only" || !slices.Equal(payload["from_variable_selector"].([]any), []any{"answer", "answer"}) {
				t.Fatal("filtered answer", payload)
			}
		case "workflow_finished":
			end := frame["data"].(engine.Fields)
			if end["status"] != "succeeded" || end["total_steps"] != float64(3) || end["outputs"].(engine.Fields)["answer"] != "only" {
				t.Fatal("result", end)
			}
		}
	}
	if !slices.Equal(kinds, want) || !slices.Equal(ids, []string{"start", "start", "branch", "branch", "answer", "answer"}) {
		t.Fatal("branch event order", kinds, ids)
	}
}
