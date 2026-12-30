package domain

import (
	"context"
	"math"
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

func WorkflowTraceDue(status string, finished, now time.Time) bool {
	switch status {
	case "succeeded", "partial-succeeded", "failed", "stopped":
		return !finished.IsZero() && !now.Before(finished.Add(traceSettle))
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
