package domain

import (
	"encoding/json"
	"testing"
)

func TestTraceTreeAssembly(t *testing.T) {
	const id = "12345678901234567890123456789012"
	const root = "aaaaaaaaaaaaaaaa"
	const base = "bbbbbbbbbbbbbbbb"
	const missing = "cccccccccccccccc"
	const omitted = "dddddddddddddddd"
	const sibling = "eeeeeeeeeeeeeeee"
	outer := json.RawMessage(`{"trace_id":"12345678901234567890123456789012","root_span_id":"aaaaaaaaaaaaaaaa","spans":[{"id":"aaaaaaaaaaaaaaaa","kind":"llm","name":"root","parent_id":null,"start_time":"2026-10-01T12:00:00Z","end_time":null,"status":"ok","metadata":{"prompt_tokens":5,"completion_tokens":6,"total_price":"0.1","currency":"USD"}}]}`)
	batch := func(inv, span, parent string) TraceBatch {
		t.Helper()
		raw, err := json.Marshal([]AgentSpan{{ID: span, Parent: &parent, Name: "op", Start: 1, End: 30000000, Status: "error", Attributes: map[string]any{"tenant_id": "other", "gen_ai.prompt": "private"}}})
		if err != nil {
			t.Fatal(err)
		}
		return TraceBatch{Invocation: inv, Spans: raw}
	}
	e := TraceEnvelope{Ref: TraceRunRef{Tenant: "trusted", App: "app", ID: "run"}, TraceID: id, Session: "session", Outer: outer,
		Invocations: []TraceInvocation{
			{ID: "child", Span: omitted, Parent: missing, Final: true, Call: "child"},
			{ID: "lost", Span: missing, Parent: base, Call: "pending"},
			{ID: "ok", Span: sibling, Parent: base, Final: true, Call: "other"},
			{ID: "top", Span: base, Parent: root, Attempt: 1, Final: true},
		},
		Batches: []TraceBatch{
			batch("child", "1111111111111111", omitted),
			batch("ok", "2222222222222222", sibling),
			batch("top", "3333333333333333", "4444444444444444"),
			batch("top", "4444444444444444", base),
			batch("top", "4444444444444444", base),
		}}
	tree, code := e.ExportTree()
	if code != "" || len(tree.Spans) != 6 {
		t.Fatal(code, len(tree.Spans))
	}
	for i, want := range []string{root, base, sibling, "2222222222222222", "4444444444444444", "3333333333333333"} {
		s := tree.Spans[i]
		if s.ID != want || s.Attributes["tenant_id"] != "trusted" || s.Inputs != nil {
			t.Fatal(i, want, s)
		}
	}
	first := tree.Spans[0]
	if !first.End.Equal(first.Start) || first.Usage == nil || first.Usage.Total != 11 || first.Cost == nil || first.Cost.Amount != 0.1 {
		t.Fatal(first)
	}
	if top := tree.Spans[1]; top.Name != "Agent attempt 2" || top.Status != "error" || top.Error == nil || *top.Error != "Agent operation failed" {
		t.Fatal(top)
	}
	if child := tree.Spans[2]; child.Name != "Agent Call" || child.Attributes["dify.agent.call_id"] != "other" {
		t.Fatal(child)
	}

	rejected := func(want string, items ...TraceBatch) {
		t.Helper()
		bad := e
		bad.Batches = append([]TraceBatch{e.Batches[1]}, items...)
		if _, code := bad.ExportTree(); code != want {
			t.Fatal(code, want)
		}
	}
	rejected("tracing_invocation_empty")
	rejected("tracing_invocation_not_found", batch("other", "5555555555555555", base))
	rejected("tracing_span_conflict", e.Batches[3], batch("top", "4444444444444444", root))
	rejected("tracing_invocation_parent_invalid", e.Batches[2])
	cycle := batch("top", "4444444444444444", "3333333333333333")
	rejected("tracing_invocation_root_missing", e.Batches[2], cycle)
	rejected(invalidTrace, e.Batches[2], cycle, batch("top", "7777777777777777", base))
}
