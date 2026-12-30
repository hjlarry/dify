package domain

import (
	"cmp"
	"maps"
	"slices"
	"time"
)

func traceStatus(status, reason string) string {
	if reason != "" || status == "failed" || status == "exception" {
		return "error"
	}
	return "ok"
}

func outerMetadata(key string) bool {
	switch key {
	case "workflow_id", "workflow_run_id", "workflow_app_log_id", "node_id", "node_execution_id", "node_type",
		"status", "trace_entity_type", "wrapper_type", "wrapper_index", "container_execution_id", "tenant_id", "app_id",
		"agent_id", "user_id", "conversation_id", "external_trace_id", "message_execution_state",
		"parent_workflow_run_id", "parent_node_execution_id", "linked_parent_workflow_run_id", "linked_parent_node_execution_id",
		"linked_parent_application_trace_id", "linked_parent_trace_id":
		return true
	}
	return false
}

func (s TraceSnapshot) terminal(user string, spans []TraceSpan) (TraceTree, error) {
	for i := range spans {
		v := &spans[i]
		v.Name = traceText(v.Name)
		if v.End.Before(v.Start) {
			v.End = v.Start
		}
		if s.Content {
			v.Inputs, v.Outputs = sanitizeTrace(v.Inputs, 0), sanitizeTrace(v.Outputs, 0)
		} else {
			v.Inputs, v.Outputs = nil, nil
		}
		if v.Error != nil {
			reason := "Application execution failed"
			if s.Content {
				reason = traceText(*v.Error)
			}
			v.Error = &reason
		}
		allowed := map[string]any{}
		for k, value := range v.Attributes {
			if value != nil && (s.Content || outerMetadata(k)) {
				allowed[k] = value
			}
		}
		v.Attributes = sanitizeTrace(allowed, 0).(map[string]any)
	}
	tree := TraceTree{TraceID: s.TraceID, Session: &s.Session, Spans: spans}
	if user != "" {
		tree.User = &user
	}
	if !tree.valid() {
		return TraceTree{}, ErrTracePayload
	}
	return tree, nil
}

type MessageTerminal struct {
	Start, End      time.Time
	User, Failure   string
	Inputs, Outputs any
	Attributes      map[string]any
}

func (s TraceSnapshot) MessageTree(m MessageTerminal) (TraceTree, error) {
	// Agent invocations provide their own model spans. A synthetic message
	// LLM would count the same work twice.
	attrs := map[string]any{}
	maps.Copy(attrs, m.Attributes)
	attrs["trace_entity_type"] = "message"
	root := TraceSpan{ID: s.Root, Name: "message", Kind: "chain", Start: m.Start, End: m.End, Status: traceStatus("", m.Failure),
		Inputs: m.Inputs, Outputs: m.Outputs, Attributes: attrs}
	if m.Failure != "" {
		root.Error = &m.Failure
	}
	return s.terminal(m.User, []TraceSpan{root})
}

func (s TraceSnapshot) PreviewTree(n TraceNode) (TraceTree, error) {
	root := TraceSpan{ID: s.Root, Name: cmp.Or(n.Title, "Agent preview"), Kind: "agent", Start: n.Start, End: n.End, Status: traceStatus("", n.Failure),
		Attributes: map[string]any{"node_execution_id": n.ID, "node_id": n.Node, "source": "single_step"}}
	if n.Failure != "" {
		msg := "Node execution failed"
		if s.Content {
			msg = n.Failure
		}
		root.Error = &msg
	}
	if s.Content {
		root.Inputs, root.Outputs = sanitizeTrace(n.Inputs, 0), sanitizeTrace(n.Outputs, 0)
	}
	if root.End.Before(root.Start) {
		root.End = root.Start
	}
	t := TraceTree{TraceID: s.TraceID, Session: &s.Session, Spans: []TraceSpan{root}}
	if !t.valid() {
		return TraceTree{}, ErrTracePayload
	}
	return t, nil
}

type WorkflowTerminal struct {
	User, Workflow, Message, Query, Status, Failure string
	Start, End, MessageStart                        time.Time
	Inputs, Outputs, Attributes                     map[string]any
	Nodes                                           []TraceNode
}

func (s TraceSnapshot) WorkflowTree(w WorkflowTerminal) (TraceTree, error) {
	root := TraceSpan{ID: TraceSpanID(s.Source), Name: "workflow", Kind: "chain", Start: w.Start, End: w.End, Status: traceStatus(w.Status, w.Failure),
		Inputs: w.Inputs, Outputs: w.Outputs, Attributes: map[string]any{}}
	if w.Failure != "" {
		root.Error = &w.Failure
	}
	maps.Copy(root.Attributes, w.Attributes)
	root.Attributes["workflow_id"], root.Attributes["workflow_run_id"] = w.Workflow, s.Source
	spans := make([]TraceSpan, 0, len(w.Nodes)+2)
	if w.Message != "" {
		msg := root
		msg.Name, msg.ID = "message", TraceSpanID(w.Message)
		if !w.MessageStart.IsZero() {
			msg.Start = w.MessageStart
		}
		if w.Query != "" {
			msg.Inputs = w.Query
		}
		msg.Attributes = map[string]any{}
		maps.Copy(msg.Attributes, w.Attributes)
		msg.Attributes["trace_entity_type"] = "message"
		spans = append(spans, msg)
		root.Parent = &msg.ID
	}
	spans = append(spans, root)
	parents, wrappers := traceHierarchy(w.Nodes)
	expected := len(spans) + len(w.Nodes) + len(wrappers)
	ids := make(map[string]string, len(w.Nodes)+len(wrappers))
	for _, n := range w.Nodes {
		ids[n.ID] = TraceSpanID(n.ID)
	}
	for _, group := range wrappers {
		ids[group.ID] = TraceSpanID(group.ID)
	}
	children := make(map[string][]TraceSpan)
	add := func(span TraceSpan, parent string) {
		id := cmp.Or(ids[parent], root.ID)
		span.Parent = &id
		children[id] = append(children[id], span)
	}
	for _, g := range wrappers {
		wrap := TraceSpan{ID: ids[g.ID], Name: g.Kind + "[" + g.Index + "]", Kind: "chain", Start: g.Start, End: g.End, Status: "ok",
			Attributes: map[string]any{"wrapper_type": g.Kind, "wrapper_index": g.Index, "container_execution_id": g.Parent}}
		if g.Failed {
			wrap.Status = "error"
			msg := "wrapper child failed"
			wrap.Error = &msg
		}
		add(wrap, g.Parent)
	}
	for _, n := range w.Nodes {
		add(n.span(ids[n.ID]), parents[n.ID])
	}
	// Emit a full level at a time in stable start-time order. Parallel branches
	// and wrapped iterations can complete in a different order on each replay.
	for level := children[root.ID]; len(level) > 0; {
		slices.SortFunc(level, func(a, b TraceSpan) int {
			if c := a.Start.Compare(b.Start); c != 0 {
				return c
			}
			return cmp.Compare(a.ID, b.ID)
		})
		spans = append(spans, level...)
		var next []TraceSpan
		for _, n := range level {
			next = append(next, children[n.ID]...)
			delete(children, n.ID)
		}
		level = next
	}
	if len(spans) != expected {
		return TraceTree{}, ErrTracePayload
	}
	return s.terminal(w.User, spans)
}
