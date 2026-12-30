package domain

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestTraceBusinessTerminal(t *testing.T) {
	at := time.Date(2026, 7, 1, 8, 9, 10, 0, time.UTC)
	s := TraceSnapshot{Ref: TraceRunRef{ID: "run"}, Source: "workflow", Root: TraceSpanID("workflow"), TraceID: strings.Repeat("a", 32), Session: "session"}
	wrapper := TraceNode{ID: "it", Node: "i", Type: "iteration", Status: "succeeded", Start: at, End: at.Add(time.Minute)}
	model := TraceNode{ID: "model", Node: "llm-1", Title: "Answer", Type: "llm", Start: at.Add(time.Second), End: at.Add(5 * time.Second),
		Status: "failed", Failure: "private", Inputs: map[string]any{"raw": "ignored"},
		Outputs: map[string]any{"text": "private"},
		Process: map[string]any{"prompts": []any{"private"}, "model_name": "m", "model_provider": "demo",
			"usage":                map[string]any{"prompt_tokens": 2, "completion_tokens": 3, "time_to_first_token": 0.125},
			"__dify_retry_history": []any{map[string]any{"retry_index": json.Number("1"), "error": "private", "inputs": "never-copy"}}},
		Metadata: map[string]any{"iteration_id": "i", "iteration_index": json.Number("0"), "currency": "USD", "total_price": 1.2}}
	w := WorkflowTerminal{Message: "msg", Workflow: "wf", Start: at, End: at.Add(time.Minute), MessageStart: at.Add(-time.Second),
		Inputs: map[string]any{"field": "private"}, Query: "private", Attributes: map[string]any{"user_id": "user", "app_name": "private"},
		Nodes: []TraceNode{model, wrapper}}
	for _, content := range []bool{false, true} {
		s.Content = content
		tree, err := s.WorkflowTree(w)
		if err != nil || len(tree.Spans) != 5 {
			t.Fatal(err, tree)
		}
		var prev string
		for i, name := range []string{"message", "workflow", "iteration", "iteration[0]", "llm_Answer"} {
			span := tree.Spans[i]
			if span.Name != name || i > 0 && (span.Parent == nil || *span.Parent != prev) {
				t.Fatal(i, span)
			}
			prev = span.ID
		}
		llm := tree.Spans[4]
		if llm.Usage == nil || llm.Usage.Total != 5 || llm.Cost == nil || llm.Cost.Amount != 1.2 || llm.FirstToken == nil || *llm.FirstToken != 0.125 {
			t.Fatal(llm)
		}
		if tree.Spans[3].Status != "error" || llm.Status != "error" || llm.Error == nil {
			t.Fatal("missing errors")
		}
		raw, _ := json.Marshal(tree)
		if strings.Contains(string(raw), "private") != content || strings.Contains(string(raw), "never-copy") || strings.Contains(string(raw), "retry_attempts") != content {
			t.Fatal("content policy")
		}
	}
	s.Content = false
	msg, err := s.MessageTree(MessageTerminal{Start: at, End: at, Failure: "private", Inputs: "private", Outputs: "private"})
	if err != nil || len(msg.Spans) != 1 || msg.Spans[0].Inputs != nil || *msg.Spans[0].Error != "Application execution failed" {
		t.Fatal(msg, err)
	}
	preview, err := s.PreviewTree(model)
	if err != nil || len(preview.Spans) != 1 || preview.Spans[0].Outputs != nil || *preview.Spans[0].Error != "Node execution failed" || preview.Spans[0].Attributes["source"] != "single_step" {
		t.Fatal(preview, err)
	}
}
