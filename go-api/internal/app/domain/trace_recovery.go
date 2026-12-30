package domain

import (
	"context"
	"encoding/json"
	"math"
	"strings"
	"time"
)

const traceSettle = 5 * time.Second

// TraceCompletion contains only progress for the owning message. Delegated
// invocations cannot delay recovery of a parent that has saved its answer.
type TraceCompletion struct {
	AgentApp, CaptureAgent bool
	Created, Updated       time.Time
	Status, Failure        string
	Latency                *float64
	Metadata               map[string]any
	HasRequired, Pending   bool
	LastFinal              time.Time
}

func (m TraceCompletion) answerSaved() bool {
	if m.Status != "normal" || !m.Updated.After(m.Created) || m.Latency == nil || *m.Latency < 0 || math.IsNaN(*m.Latency) || math.IsInf(*m.Latency, 0) {
		return false
	}
	for _, k := range []string{"annotation_reply", "retriever_resources", "reasoning"} {
		if _, ok := m.Metadata[k]; !ok {
			return false
		}
	}
	usage, _ := m.Metadata["usage"].(map[string]any)
	return traceFloat(usage["prompt_tokens"], false) != nil && traceFloat(usage["completion_tokens"], false) != nil
}

// A missing terminal can be recovered after the message writer and required
// Agent invocations have both settled. An idle or paused stream is not proof
// of a terminal. Returning a code closes the run without exporting.
func (m TraceCompletion) Due(now time.Time, wait time.Duration) (bool, string) {
	stopping := m.AgentApp && m.Metadata["agent_stop_requested"] == true
	failed := m.Status == "error" && m.Failure != ""
	if m.Status == "paused" && !stopping {
		return false, ""
	}
	if m.Pending {
		if (failed || stopping) && now.After(m.Updated.Add(wait)) {
			return false, "agent_trace_collection_incomplete"
		}
		return false, ""
	}
	anchor := m.Updated
	if m.LastFinal.After(anchor) {
		anchor = m.LastFinal
	}
	if stopping {
		if now.After(anchor.Add(wait)) {
			return false, "business_terminal_not_persisted"
		}
		return false, ""
	}
	if m.CaptureAgent && !m.HasRequired || now.Before(anchor.Add(traceSettle)) {
		return false, ""
	}
	if failed || m.answerSaved() {
		return true, ""
	}
	if !m.LastFinal.IsZero() && now.After(m.LastFinal.Add(wait)) {
		return false, "business_terminal_not_persisted"
	}
	return false, ""
}

func (w WorkflowTerminal) TraceDue(now time.Time, direct bool) bool {
	switch w.Status {
	case "succeeded", "partial-succeeded", "failed", "stopped":
		return !w.End.IsZero() && (direct || !now.Before(w.End.Add(traceSettle)))
	}
	return false
}

type TraceMessage struct {
	Message  MessageTerminal
	Progress TraceCompletion
	Query    string
}

type TraceTerminals interface {
	TraceWorkflowRecord(context.Context, TraceSnapshot) (WorkflowTerminal, error)
	TracePreviewRecord(context.Context, TraceSnapshot) (TraceNode, error)
	PendingTraceTerminals(context.Context) ([]TraceSnapshot, error)
	StoreTraceTerminal(ctx context.Context, s TraceSnapshot, tree TraceTree, code string) error
	TraceMessageRecord(context.Context, TraceSnapshot) (TraceMessage, error)
}

// The Agent runtime owns the explicit outcome, including a stop observed
// before the final message update. Preserve the user's query on early
// failures without fabricating a model prompt.
func (m TraceMessage) RuntimeTerminal(outcome, answer string, now time.Time) MessageTerminal {
	v := m.Message
	v.End = now
	if m.Query != "" && emptyTraceInput(v.Inputs) {
		v.Inputs = map[string]any{"query": m.Query}
	}
	if v.Attributes == nil {
		v.Attributes = map[string]any{}
	}
	v.Attributes["message_execution_state"] = outcome
	if outcome == "succeeded" {
		v.Outputs = answer
	} else {
		v.Failure = "Agent message " + outcome
	}
	return v
}

func emptyTraceInput(v any) bool {
	if s, ok := v.(string); ok {
		if strings.TrimSpace(s) == "" {
			return true
		}
		if json.Unmarshal([]byte(s), &v) != nil {
			return false
		}
	}
	switch x := v.(type) {
	case nil:
		return true
	case string:
		return x == ""
	case []any:
		return len(x) == 0
	case map[string]any:
		return len(x) == 0
	}
	return false
}
