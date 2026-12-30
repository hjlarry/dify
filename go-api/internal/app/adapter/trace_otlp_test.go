package adapter

import (
	"strings"
	"testing"
	"time"

	common "go.opentelemetry.io/proto/otlp/common/v1"

	"github.com/langgenius/dify/go-api/internal/app/domain"
)

func exampleTrace() domain.TraceTree {
	session, actor, model := "group", "tester", "model"
	root, child := "aaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbb"
	first := 0.125
	at := time.Date(2026, 4, 1, 1, 0, 0, 0, time.UTC)
	return domain.TraceTree{TraceID: "0123456789abcdef0123456789abcdef", Session: &session, User: &actor, Spans: []domain.TraceSpan{
		{ID: root, Name: "Test", Kind: "chain", Status: "ok", Start: at, End: at.Add(time.Second), Attributes: map[string]any{"app_id": "app", "total": int64(25), "is_root": true}},
		{ID: child, Parent: &root, Name: "Generate", Kind: "llm", Status: "ok", Start: at, End: at.Add(time.Second),
			Inputs: []any{map[string]any{"role": "user", "text": "prompt"}}, Outputs: "answer", Model: &model,
			Usage: &domain.TraceUsage{Prompt: 15, Completion: 10, Total: 25}, Cost: &domain.TraceCost{Amount: 0.08, Currency: "USD"}, FirstToken: &first},
	}}
}

func TestTraceOTLPEncoding(t *testing.T) {
	tree := exampleTrace()
	attrMap := func(attrs []*common.KeyValue) map[string]*common.AnyValue {
		m := map[string]*common.AnyValue{}
		for _, item := range attrs {
			m[item.Key] = item.Value
		}
		return m
	}
	reqs, links, err := encodeTrace("langfuse", "https://example.com/project/test", tree, 1)
	if err != nil || len(reqs) != 2 || links.ProviderID != tree.TraceID || links.TraceURL != "https://example.com/project/test/traces/"+tree.TraceID || links.SpanURLs[tree.Spans[1].ID] != links.TraceURL+"?observation=bbbbbbbbbbbbbbbb" {
		t.Fatal(err, links)
	}
	root := reqs[0].ResourceSpans[0].ScopeSpans[0].Spans[0]
	child := reqs[1].ResourceSpans[0].ScopeSpans[0].Spans[0]
	if string(child.ParentSpanId) != string(root.SpanId) || len(root.TraceId) != 16 || child.Flags != 1 || child.EndTimeUnixNano-root.StartTimeUnixNano != 1e9 {
		t.Fatal(child)
	}
	a := attrMap(root.Attributes)
	if a["langfuse.trace.metadata.total"].GetIntValue() != 25 || !a["langfuse.trace.metadata.is_root"].GetBoolValue() || a["langfuse.session.id"].GetStringValue() != "group" {
		t.Fatal(a)
	}
	b := attrMap(child.Attributes)
	for k, want := range map[string]string{"type": "generation", "model.name": "model", "input": `[{"content":"prompt","role":"user"}]`,
		"output": `[{"content":"answer","role":"assistant"}]`, "completion_start_time": "2026-04-01T01:00:00.125000+00:00",
		"usage_details": `{"input":15,"output":10,"total":25}`, "cost_details": `{"total":0.08}`} {
		if got := b["langfuse.observation."+k].GetStringValue(); got != want {
			t.Fatal(k, got)
		}
	}

	const project = "https://example.com/o/team/projects/p/project/"
	reqs, links, err = encodeTrace("langsmith", project, tree, maxTraceRequest)
	const id = "27eba695-193d-5bfe-8393-5a11b05f83ff"
	if err != nil || links.ProviderID != "01234567-89ab-cdef-0123-456789abcdef" || links.SpanURLs[tree.Spans[1].ID] != project+"r/"+id || links.TraceURL != project+"r/"+links.ProviderID {
		t.Fatal(err, links)
	}
	b = attrMap(reqs[0].ResourceSpans[0].ScopeSpans[0].Spans[1].Attributes)
	if b["langsmith.span.parent_id"].GetStringValue() != links.ProviderID || b["langsmith.span.id"].GetStringValue() != id || b["gen_ai.usage.total_tokens"].GetIntValue() != 25 ||
		!strings.Contains(b["output.value"].GetStringValue(), `"total_cost":0.08`) || !strings.Contains(b["input.value"].GetStringValue(), `"text":"prompt"`) {
		t.Fatal(b)
	}
	tree.Spans[1].Cost.Currency = "EUR"
	reqs, links, err = encodeTrace("langsmith", "https://example.com/projects", tree, maxTraceRequest)
	if err != nil || links.TraceURL != "" || len(links.SpanURLs) != 0 || strings.Contains(reqs[0].String(), "total_cost") {
		t.Fatal(err, links)
	}
}
