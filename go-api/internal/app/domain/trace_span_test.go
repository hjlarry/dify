package domain

import (
	"testing"
	"time"
)

func TestTraceSpanNormalization(t *testing.T) {
	parent := "bbbbbbbbbbbbbbbb"
	msg := "provider token=private"
	raw := AgentSpan{ID: "1111222233334444", Parent: &parent, Name: "model", Start: 1788880000000000550, End: 1788880000000555550, Status: "error", Message: &msg,
		Attributes: map[string]any{"gen_ai.operation.name": "chat", "gen_ai.response.model": "fast", "gen_ai.request.model": "auto",
			"dify.llm.total_price": "0.01234", "gen_ai.usage.input_tokens": 30, "gen_ai.usage.output_tokens": 11, "gen_ai.usage.input_tokens.cached": 12,
			"gen_ai.input.messages": `[{"secret":"private","content":"ok"}]`, "gen_ai.completion": "answer", "dify.agent_id": "x", "customer_id": "private", "gen_ai.response.time_to_first_token": 0.056}}
	s := raw.normalized(false)
	if !s.valid() || s.Kind != "llm" || s.Usage == nil || *s.Usage != (TraceUsage{30, 11, 41}) || s.Cost == nil || *s.Cost != (TraceCost{0.01234, "USD"}) || s.Model == nil || *s.Model != "fast" || s.FirstToken == nil || *s.FirstToken != 0.056 {
		t.Fatal(s)
	}
	if s.Error == nil || *s.Error != "Agent operation failed" || s.Inputs != nil || s.Outputs != nil || s.Attributes["customer_id"] != nil || s.Attributes["cache_read_tokens"] != 12 {
		t.Fatal(s)
	}
	// datetime.fromtimestamp sees the first fractional part just below 0.5µs.
	if s.Start.Nanosecond() != 0 || s.End.Nanosecond() != 556000 {
		t.Fatal(s.Start, s.End)
	}
	s = raw.normalized(true)
	if *s.Error != "provider token=[redacted]" || s.Outputs != "answer" || s.Inputs.([]any)[0].(map[string]any)["secret"] != "[redacted]" || s.Attributes["gen_ai.completion"] != nil {
		t.Fatal(s)
	}
	raw.Attributes["openinference.span.kind"] = "AGENT"
	s = raw.normalized(false)
	if s.Kind != "agent" || s.Cost != nil || s.Usage != nil || s.FirstToken != nil || s.Attributes["aggregate_prompt_tokens"] != int64(30) {
		t.Fatal(s)
	}
}

func TestTraceTreeValidation(t *testing.T) {
	root := TraceSpan{ID: "aaaaaaaaaaaaaaaa", Name: "start", Kind: "chain", Start: time.Now(), End: time.Now(), Status: "ok"}
	child := root
	child.ID, child.Parent = "bbbbbbbbbbbbbbbb", &root.ID
	tree := TraceTree{TraceID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Spans: []TraceSpan{root, child}}
	if !tree.valid() {
		t.Fatal(tree)
	}
	for _, spans := range [][]TraceSpan{{root, root}, {child, root}, {root, child, child}, {}} {
		tree.Spans = spans
		if tree.valid() {
			t.Fatal(spans)
		}
	}
	tree.Parent = &TraceParent{ID: root.ID, Start: root.Start}
	tree.Spans = []TraceSpan{child}
	if !tree.valid() {
		t.Fatal("parent reference")
	}
	for _, id := range []string{"0000000000000000", "0123456789abcdefa", "0123456789abcdeA", "g123456789abcdef"} {
		if validTraceID(id, 16) {
			t.Fatal(id)
		}
	}
}
