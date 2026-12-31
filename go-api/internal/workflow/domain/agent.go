package domain

import (
	"context"
	"errors"

	"github.com/langgenius/dify/go-api/internal/platform/errtext"
)

var (
	ErrAgentUnavailable = errtext.New("Agent backend unavailable")
	ErrAgentRequest     = errors.New("invalid Agent run request")
	ErrAgentStream      = errors.New("invalid Agent event stream")
	ErrAgentInterrupted = errtext.New("Agent event stream ended before a terminal event")
	ErrAgentConflict    = errtext.New("Agent run idempotency conflict")
)

type AgentLayer struct {
	Name   string         `json:"name"`
	Config map[string]any `json:"config,omitempty"`
}

type AgentComposition struct {
	Version int          `json:"schema_version"`
	Layers  []AgentLayer `json:"layers"`
}

// AgentRunRequest is sent only to the deployment's configured service. Do
// not include the private composition or session state in workflow logs.
type AgentRunRequest struct {
	Launch      *CallLaunch      `json:"-"`
	Composition AgentComposition `json:"composition"`
	Key         string           `json:"idempotency_key"`
	Metadata    map[string]any   `json:"metadata,omitempty"`
	Snapshot    map[string]any   `json:"session_snapshot,omitempty"`
	ToolLimits  AgentToolLimits  `json:"initial_tool_call_limits,omitempty"`
}
type AgentRun struct {
	ID     string `json:"run_id"`
	Status string `json:"status"`
}

type AgentEvent struct {
	// Fingerprint is the private terminal identity for a paged child run.
	Fingerprint string          `json:"-"`
	ID          string          `json:"id"`
	Run         string          `json:"run_id"`
	Type        string          `json:"type"`
	Delta       string          `json:"agent_message_delta"`
	Data        map[string]any  `json:"data"`
	ToolLimits  AgentToolLimits `json:"tool_call_limits"`
}

func (e AgentEvent) Terminal() bool {
	return e.Type == "run_succeeded" || e.Type == "run_failed" || e.Type == "run_cancelled"
}

type AgentBackend interface {
	Create(context.Context, AgentRunRequest) (AgentRun, error)
	Events(ctx context.Context, run, after string, receive func(AgentEvent) error) error
	Cancel(ctx context.Context, run, reason string) error
}
