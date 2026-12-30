package adapter

import (
	"encoding/json"
	"maps"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
)

func langfuseMessages(value any, role string) any {
	if value == nil {
		return nil
	}
	encoded, _ := json.Marshal(traceMessages(value, role))
	return string(encoded)
}

func traceMessages(value any, role string) any {
	switch v := value.(type) {
	case string:
		return []any{map[string]any{"role": role, "content": v}}
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = item
			if m, ok := item.(map[string]any); ok {
				_, hasRole := m["role"]
				_, hasContent := m["content"]
				if text, present := m["text"]; present && hasRole && !hasContent {
					copy := maps.Clone(m)
					copy["content"] = text
					delete(copy, "text")
					out[i] = copy
				}
			}
		}
		return out
	}
	return value
}

func langfuseAttrs(t domain.TraceTree, i int) map[string]any {
	s := t.Spans[i]
	const obs = "langfuse.observation."
	a := map[string]any{"langfuse.trace.name": t.Spans[0].Name, obs + "type": s.Kind,
		obs + "input": langfuseMessages(s.Inputs, "user"), obs + "output": langfuseMessages(s.Outputs, "assistant"), obs + "metadata.dify_span_kind": s.Kind}
	if t.User != nil {
		a["langfuse.user.id"] = *t.User
	}
	if t.Session != nil {
		a["langfuse.session.id"] = *t.Session
	}
	for k, v := range s.Attributes {
		a[obs+"metadata."+k] = v
		if i == 0 {
			a["langfuse.trace.metadata."+k] = v
		}
	}
	if i == 0 {
		a["langfuse.trace.metadata.dify_trace_id"] = t.TraceID
		delete(a, "langfuse.trace.metadata.external_trace_id")
		if t.External != nil {
			a["langfuse.trace.metadata.external_trace_id"] = *t.External
		}
	}
	if s.Kind == "llm" {
		a[obs+"type"] = "generation"
		if s.Model != nil {
			a[obs+"model.name"] = *s.Model
		}
		if u := s.Usage; u != nil {
			a[obs+"usage_details"] = map[string]int64{"input": u.Prompt, "output": u.Completion, "total": u.Total}
		}
		if c := s.Cost; c != nil && strings.EqualFold(c.Currency, "USD") {
			a[obs+"cost_details"] = map[string]float64{"total": c.Amount}
		}
		if s.FirstToken != nil {
			at := s.Start.Add(time.Duration(*s.FirstToken * 1e9)).Round(time.Microsecond).UTC()
			layout := "2006-01-02T15:04:05+00:00"
			if at.Nanosecond() != 0 {
				layout = "2006-01-02T15:04:05.000000+00:00"
			}
			a[obs+"completion_start_time"] = at.Format(layout)
		}
	}
	return a
}

func langsmithPayload(v any, key string) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return maps.Clone(m)
	}
	if v == nil {
		return map[string]any{}
	}
	return map[string]any{key: v}
}

// Preserve the run IDs of the former writer. OTLP span IDs alone are only
// 64 bits and do not identify the old Console deep links.
func langsmithAttrs(t domain.TraceTree, i int, traceID uuid.UUID) map[string]any {
	runID := func(span string) string {
		if span == t.Spans[0].ID {
			return traceID.String()
		}
		return uuid.NewSHA1(traceID, []byte(span)).String()
	}
	s := t.Spans[i]
	kind := s.Kind
	if kind == "agent" {
		kind = "chain"
	}
	a := map[string]any{"langsmith.span.kind": kind, "langsmith.trace.id": traceID.String(), "langsmith.span.id": runID(s.ID)}
	if s.Parent != nil {
		a["langsmith.span.parent_id"] = runID(*s.Parent)
	}
	for k, v := range s.Attributes {
		a["langsmith.metadata."+k] = v
	}
	a["langsmith.metadata.dify_trace_id"] = t.TraceID
	if t.Session != nil {
		a["langsmith.metadata.session_id"] = *t.Session
	}
	if t.External != nil {
		a["langsmith.metadata.external_trace_id"] = *t.External
	}
	out := langsmithPayload(s.Outputs, "output")
	if s.Kind == "llm" {
		usage := map[string]any{}
		if s.Model != nil {
			a["langsmith.metadata.ls_model_name"] = *s.Model
			a["gen_ai.request.model"] = *s.Model
			if s.Provider != nil {
				a["langsmith.metadata.ls_provider"] = *s.Provider
				a["gen_ai.provider.name"] = *s.Provider
			}
		}
		if u := s.Usage; u != nil {
			usage["input_tokens"], usage["output_tokens"], usage["total_tokens"] = u.Prompt, u.Completion, u.Total
			a["gen_ai.usage.input_tokens"], a["gen_ai.usage.output_tokens"], a["gen_ai.usage.total_tokens"] = u.Prompt, u.Completion, u.Total
		}
		if cached, ok := s.Attributes["cache_read_tokens"]; ok {
			a["gen_ai.usage.cache_read.input_tokens"] = cached
		}
		if c := s.Cost; c != nil && strings.EqualFold(c.Currency, "USD") {
			usage["total_cost"] = c.Amount
		}
		if len(usage) > 0 {
			out["usage_metadata"] = usage
		}
	}
	input, _ := json.Marshal(langsmithPayload(s.Inputs, "input"))
	output, _ := json.Marshal(out)
	a["input.value"], a["output.value"] = string(input), string(output)
	return a
}
