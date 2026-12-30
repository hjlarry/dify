package domain

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// TraceTree is the provider-neutral payload stored on application_trace_runs.
// A completed unit starts at its own root and lists parents before children.
type TraceTree struct {
	TraceID  string       `json:"trace_id"`
	External *string      `json:"external_trace_id"`
	Session  *string      `json:"session_id"`
	User     *string      `json:"user_id"`
	Parent   *TraceParent `json:"parent"`
	Spans    []TraceSpan  `json:"spans"`
}

type TraceParent struct {
	ID    string    `json:"span_id"`
	Start time.Time `json:"start_time"`
}

type TraceUsage struct {
	Prompt     int64 `json:"prompt_tokens"`
	Completion int64 `json:"completion_tokens"`
	Total      int64 `json:"total_tokens"`
}

type TraceCost struct {
	Amount   float64 `json:"amount"`
	Currency string  `json:"currency"`
}

type TraceSpan struct {
	ID         string         `json:"span_id"`
	Parent     *string        `json:"parent_span_id"`
	Name       string         `json:"name"`
	Kind       string         `json:"kind"`
	Start      time.Time      `json:"start_time"`
	End        time.Time      `json:"end_time"`
	Status     string         `json:"status"`
	Error      *string        `json:"error"`
	Inputs     any            `json:"inputs"`
	Outputs    any            `json:"outputs"`
	Model      *string        `json:"model_name"`
	Provider   *string        `json:"model_provider"`
	Usage      *TraceUsage    `json:"usage"`
	Cost       *TraceCost     `json:"cost"`
	FirstToken *float64       `json:"time_to_first_token"`
	Attributes map[string]any `json:"attributes"`
}

func validTraceID(value string, width int) bool {
	if len(value) != width {
		return false
	}
	nonzero := false
	for _, c := range value {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
		nonzero = nonzero || c != '0'
	}
	return nonzero
}

func (s TraceSpan) valid() bool {
	if !validTraceID(s.ID, 16) || s.Parent != nil && (!validTraceID(*s.Parent, 16) || *s.Parent == s.ID) || s.Name == "" || s.Start.IsZero() || s.End.Before(s.Start) || s.Status != "ok" && s.Status != "error" {
		return false
	}
	switch s.Kind {
	case "llm", "tool", "chain", "retriever", "agent":
	default:
		return false
	}
	if u := s.Usage; u != nil && (u.Prompt < 0 || u.Completion < 0 || u.Total < 0) {
		return false
	}
	if c := s.Cost; c != nil && (c.Amount < 0 || c.Currency == "") {
		return false
	}
	return s.FirstToken == nil || *s.FirstToken >= 0
}

func (t TraceTree) valid() bool {
	if len(t.Spans) == 0 || !validTraceID(t.TraceID, 32) {
		return false
	}
	seen := make(map[string]bool, len(t.Spans))
	for i, s := range t.Spans {
		if !s.valid() || seen[s.ID] {
			return false
		}
		if i == 0 {
			if t.Parent == nil && s.Parent != nil || t.Parent != nil && (s.Parent == nil || *s.Parent != t.Parent.ID || t.Parent.Start.IsZero()) {
				return false
			}
		} else if s.Parent == nil || !seen[*s.Parent] {
			return false
		}
		seen[s.ID] = true
	}
	return t.Parent == nil || !seen[t.Parent.ID]
}

// AgentSpan uses the runtime protocol's nanoseconds, distinct from the
// timestamps in a frozen TraceTree. Events only enter the collection store.
type AgentSpan struct {
	TraceID    string         `json:"trace_id"`
	ID         string         `json:"span_id"`
	Parent     *string        `json:"parent_span_id"`
	Name       any            `json:"name"`
	Start      int64          `json:"start_time_ns"`
	End        int64          `json:"end_time_ns"`
	Attributes map[string]any `json:"attributes"`
	Status     string         `json:"status"`
	Message    any            `json:"status_message"`
	Events     []any          `json:"events"`
}

func firstAttr(attrs map[string]any, keys ...string) any {
	for _, key := range keys {
		if v := attrs[key]; v != nil {
			return v
		}
	}
	return nil
}

func traceFloat(v any, decimal bool) *float64 {
	var n float64
	switch x := v.(type) {
	case float64:
		n = x
	case int:
		n = float64(x)
	case int64:
		n = float64(x)
	case json.Number, string:
		if _, ok := v.(string); ok && !decimal {
			return nil
		}
		parsed, err := strconv.ParseFloat(strings.TrimSpace(fmt.Sprint(x)), 64)
		if err != nil {
			return nil
		}
		n = parsed
	default:
		return nil
	}
	if math.IsNaN(n) || math.IsInf(n, 0) || n < 0 {
		return nil
	}
	return &n
}

func traceCount(v any) (int64, bool) {
	n := traceFloat(v, false)
	if n == nil || *n >= math.MaxInt64 {
		return 0, false
	}
	return int64(*n), true
}

func traceValue(v any) *string {
	if v == nil {
		return nil
	}
	s := fmt.Sprint(v)
	if s == "" {
		return nil
	}
	return &s
}

func traceContent(v any) any {
	if text, ok := v.(string); ok {
		var decoded any
		if json.Unmarshal([]byte(text), &decoded) == nil {
			v = decoded
		}
	}
	return sanitizeTrace(v, 0)
}

func agentSpanKind(a map[string]any) string {
	op, _ := a["gen_ai.operation.name"].(string)
	declared, _ := a["openinference.span.kind"].(string)
	declared = strings.ToLower(declared)
	_, tool := a["gen_ai.tool.name"]
	_, model := a["gen_ai.request.model"]
	switch {
	case op == "invoke_agent" || op == "agent" || declared == "agent":
		return "agent"
	case op == "execute_tool" || op == "tool" || tool || declared == "tool":
		return "tool"
	case op == "chat" || op == "text_completion" || op == "generate_content" || op == "embeddings" || model || declared == "llm":
		return "llm"
	case declared == "retriever":
		return "retriever"
	}
	return "chain"
}

// Python's datetime.fromtimestamp rounds the floating point unix time to
// the nearest microsecond, including a carry into the following second.
func traceInstant(ns int64) time.Time {
	seconds, frac := math.Modf(float64(ns) / 1e9)
	return time.Unix(int64(seconds), int64(math.RoundToEven(frac*1e6))*1000).UTC()
}

// Runtime names and status messages are strings. The stored sanitizer also
// expands embedded JSON into redacted objects or arrays.
func agentCaption(v any) string {
	if text, ok := v.(string); ok {
		return traceText(text)
	}
	if v == nil {
		return ""
	}
	raw, _ := json.Marshal(v)
	return traceText(string(raw))
}

func (raw AgentSpan) normalized(content bool) TraceSpan {
	a := safeTraceAttributes(raw.Attributes, content)
	s := TraceSpan{ID: raw.ID, Parent: raw.Parent, Name: agentCaption(raw.Name), Status: "ok", Start: traceInstant(raw.Start), End: traceInstant(raw.End), Kind: agentSpanKind(a)}
	if raw.Status == "error" {
		msg := "Agent operation failed"
		if detail := agentCaption(raw.Message); content && detail != "" {
			msg = detail
		}
		s.Status, s.Error = "error", &msg
	}
	if content {
		s.Inputs = traceContent(firstAttr(a, "gen_ai.input.messages", "gen_ai.prompt", "gen_ai.tool.call.arguments", "tool_arguments", "input", "inputs"))
		s.Outputs = traceContent(firstAttr(a, "gen_ai.output.messages", "gen_ai.completion", "gen_ai.tool.call.result", "tool_response", "output", "outputs"))
	}
	for k := range a {
		if traceContentKey(k) {
			delete(a, k)
		}
	}
	if v := firstAttr(a, "gen_ai.usage.cache_read.input_tokens", "gen_ai.usage.input_tokens.cached"); v != nil {
		a["cache_read_tokens"] = v
	}
	prompt, hasPrompt := traceCount(firstAttr(a, "gen_ai.usage.input_tokens", "llm.token_count.prompt"))
	completion, hasCompletion := traceCount(firstAttr(a, "gen_ai.usage.output_tokens", "llm.token_count.completion"))
	if s.Kind == "llm" {
		if hasPrompt || hasCompletion {
			s.Usage = &TraceUsage{Prompt: prompt, Completion: completion, Total: prompt + completion}
		}
		if price := traceFloat(a["dify.llm.total_price"], true); price != nil {
			currency := "USD"
			if v := traceValue(a["dify.llm.currency"]); v != nil {
				currency = *v
			}
			s.Cost = &TraceCost{Amount: *price, Currency: currency}
		}
		s.Model = traceValue(firstAttr(a, "gen_ai.response.model", "gen_ai.request.model", "llm.model_name"))
		s.Provider = traceValue(firstAttr(a, "gen_ai.provider.name", "gen_ai.system"))
		s.FirstToken = traceFloat(a["gen_ai.response.time_to_first_token"], false)
	} else {
		if hasPrompt {
			a["aggregate_prompt_tokens"] = prompt
		}
		if hasCompletion {
			a["aggregate_completion_tokens"] = completion
		}
	}
	s.Attributes = sanitizeTrace(a, 0).(map[string]any)
	return s
}
