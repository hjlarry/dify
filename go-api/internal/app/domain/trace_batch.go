package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"regexp"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
)

type TraceBatchError string

func (e TraceBatchError) Error() string { return string(e) }

const (
	InvalidTraceBatch      TraceBatchError = "Invalid Agent trace batch"
	TraceBatchMissing      TraceBatchError = "tracing_run_not_found"
	TraceOwnerMissing      TraceBatchError = "tracing_owner_not_found"
	TraceInvocationMissing TraceBatchError = "tracing_invocation_not_found"
	TraceBatchConflict     TraceBatchError = "tracing_batch_conflict"
	TraceCollectionClosed  TraceBatchError = "tracing_collection_closed"
	TraceIDMismatch        TraceBatchError = "tracing_trace_id_mismatch"
	TracePayloadLimit      TraceBatchError = "tracing_payload_limit"
)

type AgentTraceBatch struct {
	Run        string      `json:"run_id"`
	Invocation string      `json:"invocation_id"`
	ID         string      `json:"batch_id"`
	Spans      []AgentSpan `json:"spans"`
	Final      bool        `json:"final"`
	Digest     string      `json:"-"`
	Bytes      int64       `json:"-"`
}

func traceKeys(m map[string]any, allowed ...string) bool {
	for k := range m {
		if !slices.Contains(allowed, k) {
			return false
		}
	}
	return true
}

var traceInteger = regexp.MustCompile(`^[+-]?[0-9](_?[0-9])*(?:\.0+)?$`)

func traceNS(v any) (int64, bool) {
	if s, ok := v.(string); ok {
		// Integer fields also accept a decimal suffix containing only zeroes.
		s = strings.TrimSpace(s)
		if !traceInteger.MatchString(s) {
			return 0, false
		}
		whole, _, _ := strings.Cut(s, ".")
		v = strings.ReplaceAll(whole, "_", "")
	}
	switch n := coerceFormScalar(v, "integer").(type) {
	case int:
		return int64(n), n >= 0
	case int64:
		return n, n >= 0
	case json.Number:
		if exact, err := n.Int64(); err == nil {
			return exact, exact >= 0
		}
		f, err := n.Float64()
		return int64(f), err == nil && f >= 0 && f < math.MaxInt64 && math.Trunc(f) == f
	case float64:
		return int64(n), n >= 0 && n < math.MaxInt64 && math.Trunc(n) == n
	}
	return 0, false
}

func traceAttrs(m map[string]any) (map[string]any, bool) {
	v, present := m["attributes"]
	if !present {
		return map[string]any{}, true
	}
	a, ok := v.(map[string]any)
	return a, ok && a != nil
}

func parseAgentSpan(m map[string]any) (AgentSpan, bool) {
	var s AgentSpan
	if !traceKeys(m, "trace_id", "span_id", "parent_span_id", "name", "start_time_ns", "end_time_ns", "attributes", "status", "status_message", "events") {
		return s, false
	}
	s.TraceID, _ = m["trace_id"].(string)
	s.ID, _ = m["span_id"].(string)
	s.Status, _ = m["status"].(string)
	if !validTraceID(s.TraceID, 32) || !validTraceID(s.ID, 16) || s.Status != "ok" && s.Status != "error" {
		return s, false
	}
	if v := m["parent_span_id"]; v != nil {
		p, ok := v.(string)
		if !ok || !validTraceID(p, 16) {
			return s, false
		}
		s.Parent = &p
	}
	if v := m["status_message"]; v != nil {
		msg, ok := v.(string)
		if !ok {
			return s, false
		}
		s.Message = msg
	}
	var ok bool
	if s.Name, ok = m["name"].(string); !ok {
		return s, false
	}
	if s.Start, ok = traceNS(m["start_time_ns"]); !ok {
		return s, false
	}
	if s.End, ok = traceNS(m["end_time_ns"]); !ok || s.End < s.Start {
		return s, false
	}
	if s.Attributes, ok = traceAttrs(m); !ok {
		return s, false
	}
	s.Events = []any{}
	if v, present := m["events"]; present {
		events, ok := v.([]any)
		if !ok {
			return s, false
		}
		for _, item := range events {
			event, ok := item.(map[string]any)
			if !ok || !traceKeys(event, "name", "timestamp_ns", "attributes") {
				return s, false
			}
			name, ok := event["name"].(string)
			if !ok {
				return s, false
			}
			ts, ok := traceNS(event["timestamp_ns"])
			if !ok {
				return s, false
			}
			attrs, ok := traceAttrs(event)
			if !ok {
				return s, false
			}
			s.Events = append(s.Events, map[string]any{"name": name, "timestamp_ns": ts, "attributes": attrs})
		}
	}
	return s, true
}

// The receipt covers the validated runtime envelope, including its defaults,
// before masking. This permits exact retries across a Python to Go upgrade.
func ParseTraceBatch(m map[string]any) (AgentTraceBatch, error) {
	var b AgentTraceBatch
	if !traceKeys(m, "run_id", "invocation_id", "batch_id", "spans", "final") {
		return b, InvalidTraceBatch
	}
	for key, dest := range map[string]*string{"run_id": &b.Run, "invocation_id": &b.Invocation, "batch_id": &b.ID} {
		raw, _ := m[key].(string)
		id, err := uuid.Parse(raw)
		if err != nil {
			return b, InvalidTraceBatch
		}
		*dest = id.String()
	}
	var ok bool
	if b.Final, ok = traceFlag(m, "final", false); !ok {
		return b, InvalidTraceBatch
	}
	raw, ok := m["spans"].([]any)
	if !ok {
		return b, InvalidTraceBatch
	}
	b.Spans = make([]AgentSpan, 0, len(raw))
	for _, item := range raw {
		m, ok := item.(map[string]any)
		if !ok {
			return b, InvalidTraceBatch
		}
		s, ok := parseAgentSpan(m)
		if !ok {
			return b, InvalidTraceBatch
		}
		b.Spans = append(b.Spans, s)
	}
	canonical, err := pyjson.CompactASCII(b)
	if err != nil {
		return b, InvalidTraceBatch
	}
	digest := sha256.Sum256([]byte(canonical))
	b.Digest, b.Bytes = hex.EncodeToString(digest[:]), int64(len(canonical))
	return b, nil
}

// StoredSpans applies the frozen policy even if Console changed it while a
// tool or nested Agent was running. No raw request is kept in the receipt.
func (b AgentTraceBatch) StoredSpans(content bool) []AgentSpan {
	spans := slices.Clone(b.Spans)
	for i := range spans {
		s := &spans[i]
		s.Name = sanitizeTrace(s.Name, 0)
		s.Attributes = safeTraceAttributes(s.Attributes, content)
		if content {
			s.Message = sanitizeTrace(s.Message, 0)
			s.Events = sanitizeTrace(s.Events, 0).([]any)
		} else {
			s.Message = nil
			if s.Status == "error" {
				msg := "Agent operation failed"
				s.Message = msg
			}
			s.Events = []any{}
		}
	}
	return spans
}

type TraceBatchState struct {
	TraceID, State, PreviousInvocation, PreviousDigest string
	Final                                              bool
	SpanCount                                          int32
	Bytes                                              int64
}

// A replay succeeds even after the final batch or a provider acknowledgment.
func (s TraceBatchState) Admit(b AgentTraceBatch, maxSpans, maxBytes int) (bool, error) {
	if s.PreviousInvocation != "" {
		if s.PreviousInvocation != b.Invocation || s.PreviousDigest != b.Digest {
			return false, TraceBatchConflict
		}
		return false, nil
	}
	switch s.State {
	case "accepted", "exporting", "uncertain", "failed":
		return false, TraceCollectionClosed
	}
	if s.Final {
		return false, TraceCollectionClosed
	}
	for _, span := range b.Spans {
		if span.TraceID != s.TraceID {
			return false, TraceIDMismatch
		}
	}
	if int(s.SpanCount)+len(b.Spans) > maxSpans || b.Bytes > int64(maxBytes)-s.Bytes {
		return false, TracePayloadLimit
	}
	return true, nil
}
