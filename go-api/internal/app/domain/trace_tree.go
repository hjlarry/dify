package domain

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"time"
)

// TraceEnvelope is the immutable snapshot read after a successful claim.
// Config belongs to the capture revision and is still tenant-encrypted.
type TraceEnvelope struct {
	Ref                                  TraceRunRef
	Provider, TraceID, Session, SourceID string
	Config, Outer                        json.RawMessage
	Content                              bool
	Invocations                          []TraceInvocation
	Batches                              []TraceBatch
}

type TraceInvocation struct {
	ID, Agent, Parent, Span, Node, Call string
	Attempt                             int32
	Final                               bool
}

type TraceBatch struct {
	Invocation string
	Spans      json.RawMessage
}

const invalidTrace = "tracing_payload_invalid"

func (e TraceEnvelope) ExportTree() (TraceTree, string) {
	if len(e.Outer) == 0 || bytes.Equal(e.Outer, []byte("null")) {
		return TraceTree{}, "tracing_terminal_missing"
	}
	tree, ok := readTraceTree(e.Outer)
	if !ok {
		return TraceTree{}, invalidTrace
	}
	groups := make(map[string][]AgentSpan, len(e.Invocations))
	for _, inv := range e.Invocations {
		groups[inv.ID] = nil
	}
	for _, b := range e.Batches {
		if _, ok := groups[b.Invocation]; !ok {
			return TraceTree{}, "tracing_invocation_not_found"
		}
		var batch []AgentSpan
		if json.Unmarshal(b.Spans, &batch) != nil || batch == nil {
			return TraceTree{}, invalidTrace
		}
		groups[b.Invocation] = append(groups[b.Invocation], batch...)
	}
	skipped := omittedCalls(e.Invocations, groups)
	for _, inv := range e.Invocations {
		if skipped[inv.Span] {
			continue
		}
		spans, code := inv.subtree(groups[inv.ID], e.Content)
		if code != "" {
			return TraceTree{}, code
		}
		tree.Spans = append(tree.Spans, spans...)
	}
	// These fields come from the authenticated run, even when the runtime
	// reports its own values for them.
	trusted := map[string]any{"tenant_id": e.Ref.Tenant, "app_id": e.Ref.App, "session_id": e.Session,
		"dify.tenant_id": e.Ref.Tenant, "dify.app_id": e.Ref.App, "dify.tracing.run_id": e.Ref.ID, "dify.source.id": e.SourceID}
	for i := range tree.Spans {
		if tree.Spans[i].Attributes == nil {
			tree.Spans[i].Attributes = map[string]any{}
		}
		maps.Copy(tree.Spans[i].Attributes, trusted)
	}
	tree.TraceID, tree.Session, tree.External, tree.Parent = e.TraceID, &e.Session, nil, nil
	tree.Spans = orderTraceSpans(tree.Spans)
	if !tree.valid() {
		return TraceTree{}, invalidTrace
	}
	return tree, ""
}

// A timed-out delegated call also removes its descendants. A completed
// sibling and its billable spans must still reach the destination.
func omittedCalls(invocations []TraceInvocation, groups map[string][]AgentSpan) map[string]bool {
	children := make(map[string][]string)
	var queue []string
	for _, v := range invocations {
		children[v.Parent] = append(children[v.Parent], v.Span)
		if v.Call != "" && (!v.Final || len(groups[v.ID]) == 0) {
			queue = append(queue, v.Span)
		}
	}
	skipped := map[string]bool{}
	for i := 0; i < len(queue); i++ {
		id := queue[i]
		if !skipped[id] {
			skipped[id] = true
			queue = append(queue, children[id]...)
		}
	}
	return skipped
}

func (v TraceInvocation) subtree(raw []AgentSpan, content bool) ([]TraceSpan, string) {
	if len(raw) == 0 {
		return nil, "tracing_invocation_empty"
	}
	byID := make(map[string]int)
	branch := make([]TraceSpan, 1, 1+len(raw))
	for _, r := range raw {
		s := r.normalized(content)
		if !s.valid() {
			return nil, invalidTrace
		}
		if i, ok := byID[s.ID]; ok {
			if !reflect.DeepEqual(branch[i], s) {
				return nil, "tracing_span_conflict"
			}
			continue
		}
		byID[s.ID] = len(branch)
		branch = append(branch, s)
	}
	root := TraceSpan{ID: v.Span, Parent: &v.Parent, Kind: "agent", Name: fmt.Sprintf("Agent attempt %d", v.Attempt+1),
		Status: "ok", Start: branch[1].Start, End: branch[1].End,
		Attributes: map[string]any{"agent_id": v.Agent, "attempt": v.Attempt, "node_execution_id": nil, "invocation_id": v.ID}}
	if v.Node != "" {
		root.Attributes["node_execution_id"] = v.Node
	}
	if v.Call != "" {
		root.Name = "Agent Call"
		root.Attributes["dify.agent.call_id"] = v.Call
	}
	attached := false
	for _, s := range branch[1:] {
		if s.Parent == nil {
			return nil, "tracing_invocation_parent_invalid"
		}
		if *s.Parent == v.Span {
			attached = true
			if s.Status == "error" && root.Status != "error" {
				root.Status, root.Error = "error", s.Error
			}
		} else if _, ok := byID[*s.Parent]; !ok {
			return nil, "tracing_invocation_parent_invalid"
		}
		if s.Start.Before(root.Start) {
			root.Start = s.Start
		}
		if s.End.After(root.End) {
			root.End = s.End
		}
	}
	if !attached {
		return nil, "tracing_invocation_root_missing"
	}
	branch[0] = root
	return branch, ""
}

// Visit the first occurrence of each span in arrival order, emitting all of
// its parents first. Never repair a cycle or an orphan by inventing a root.
func orderTraceSpans(spans []TraceSpan) []TraceSpan {
	index := make(map[string]int, len(spans))
	for i, s := range spans {
		if old, ok := index[s.ID]; ok && !reflect.DeepEqual(spans[old], s) {
			return nil
		}
		index[s.ID] = i
	}
	var ordered []TraceSpan
	const (
		visiting = 1
		done     = 2
	)
	state := make(map[string]int, len(spans))
	var visit func(string) bool
	visit = func(id string) bool {
		i, ok := index[id]
		if !ok || state[id] == visiting {
			return false
		}
		if state[id] == done {
			return true
		}
		state[id] = visiting
		s := spans[i]
		if s.Parent != nil {
			if !visit(*s.Parent) {
				return false
			}
		} else if id != spans[0].ID {
			return false
		}
		state[id] = done
		ordered = append(ordered, s)
		return true
	}
	for _, s := range spans {
		if !visit(s.ID) {
			return nil
		}
	}
	return ordered
}

func readTraceTree(raw json.RawMessage) (TraceTree, bool) {
	var header struct {
		Root json.RawMessage `json:"root_span_id"`
	}
	if json.Unmarshal(raw, &header) != nil {
		return TraceTree{}, false
	}
	var t TraceTree
	if len(header.Root) > 0 {
		return legacyTraceTree(raw)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&t) != nil {
		return TraceTree{}, false
	}
	return t, t.valid()
}

// Pre-upgrade terminal snapshots used id/parent_id and stored LLM billing
// fields in metadata. A missing end time represents a zero-duration span.
func legacyTraceTree(raw json.RawMessage) (TraceTree, bool) {
	var old struct {
		ID    string `json:"trace_id"`
		Spans []struct {
			ID, Name, Kind, Status string
			Parent                 *string    `json:"parent_id"`
			Start                  time.Time  `json:"start_time"`
			End                    *time.Time `json:"end_time"`
			Error                  *string
			Inputs, Outputs        any
			Metadata               map[string]any
		}
	}
	if json.Unmarshal(raw, &old) != nil {
		return TraceTree{}, false
	}
	t := TraceTree{TraceID: old.ID}
	for _, v := range old.Spans {
		m := v.Metadata
		s := TraceSpan{ID: v.ID, Parent: v.Parent, Name: traceText(v.Name), Kind: v.Kind, Start: v.Start, End: v.Start,
			Status: v.Status, Inputs: sanitizeTrace(v.Inputs, 0), Outputs: sanitizeTrace(v.Outputs, 0),
			Attributes: sanitizeTrace(m, 0).(map[string]any)}
		if v.End != nil {
			s.End = *v.End
		}
		if v.Error != nil {
			msg := traceText(*v.Error)
			s.Error = &msg
		}
		if s.Kind == "llm" {
			s.Model, s.Provider = traceValue(m["model_name"]), traceValue(m["model_provider"])
			prompt, p := traceCount(m["prompt_tokens"])
			completion, c := traceCount(m["completion_tokens"])
			if p || c {
				total, _ := traceCount(m["total_tokens"])
				if total == 0 {
					total = prompt + completion
				}
				s.Usage = &TraceUsage{Prompt: prompt, Completion: completion, Total: total}
			}
			amount := traceFloat(m["total_price"], true)
			if currency, _ := m["currency"].(string); amount != nil && currency != "" {
				s.Cost = &TraceCost{Amount: *amount, Currency: currency}
			}
		}
		t.Spans = append(t.Spans, s)
	}
	return t, t.valid()
}
