package domain

import (
	"context"
	"errors"
)

var ErrAgentMissing = errors.New("Agent run missing")
var ErrAgentRunMismatch = errors.New("Agent run identity mismatch")

type AgentEventPage struct {
	Events []AgentEvent
	Next   string
}

type CallBackend interface {
	Create(context.Context, AgentRunRequest) (AgentRun, error)
	Cancel(ctx context.Context, run, reason string) error
	FindAdmission(ctx context.Context, key string) (string, error)
	CallEvents(ctx context.Context, run, cursor string) (AgentEventPage, error)
}

func (w CallWork) AdmissionKey() string {
	if !CallUUID(w.ID) {
		return ""
	}
	switch w.Record.Target.Kind {
	case "dify":
		return "agent-call-native:" + w.ID
	case "temporary":
		return "agent-call-temporary:" + w.ID
	}
	return ""
}
