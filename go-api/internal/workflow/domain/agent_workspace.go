package domain

import (
	"context"
	"errors"

	"github.com/langgenius/dify/go-api/internal/platform/errtext"
)

var ErrAgentBinding = errtext.New("Agent binding is unavailable")

// AgentSession material is private to the authenticated execution and must
// never be serialized with workflow inputs, outputs or debug events.
type AgentSession struct {
	Scope                                              AgentScope     `json:"-"`
	Binding, Agent, SnapshotID, Participant, Workspace string         `json:"-"`
	Home, BackendRef, EncryptedCLI                     string         `json:"-"`
	Job, Config                                        string         `json:"-"`
	Snapshot                                           map[string]any `json:"-"`
	Previous                                           string         `json:"-"`
}

func (s AgentSession) Process() map[string]any {
	p := map[string]any{
		"agent_id": s.Agent, "agent_config_snapshot_id": s.SnapshotID, "workflow_agent_binding_id": s.Binding,
		"continue_agent_session": s.Scope.Continue, "agent_session_generation": s.Scope.Generation, "agent_session_branch": s.Scope.Branch,
	}
	if s.Scope.ToolInvocation != "" {
		p["workflow_tool_invocation_id"] = s.Scope.ToolInvocation
	}
	return p
}

type AllocateAgentBinding struct {
	Tenant    string `json:"tenant_id"`
	Agent     string `json:"agent_id"`
	Binding   string `json:"binding_id"`
	Workspace string `json:"workspace_id"`
	Existing  string `json:"existing_workspace_ref,omitempty"`
	HomeRef   string `json:"home_snapshot_ref,omitempty"`
}

type AgentAllocation struct {
	BindingRef   string `json:"binding_ref"`
	WorkspaceRef string `json:"workspace_ref"`
}

type AgentAllocator interface {
	Allocate(context.Context, AllocateAgentBinding) (AgentAllocation, error)
	Destroy(ctx context.Context, allocation AgentAllocation, workspace bool) error
}

type AgentSessions interface {
	Open(context.Context, AgentScope) (AgentSession, error)
	Save(ctx context.Context, session AgentSession, snapshot map[string]any) (AgentSession, error)
}

var ErrAgentCommit = errors.New("unknown Agent workspace commit outcome")

// AgentTarget is a detached allocation plan. The store checks the same
// target under lock after the remote operation and before attaching it.
type AgentTarget struct {
	Binding, Agent, Snapshot, Home, HomeRef, Workspace, Existing, Job, Config string
}
type AgentProvision struct {
	Target     AgentTarget
	Request    AllocateAgentBinding
	Allocation AgentAllocation
}

type AgentHomeRequest struct {
	Tenant     string `json:"tenant_id"`
	Agent      string `json:"agent_id"`
	ID         string `json:"home_snapshot_id"`
	BindingRef string `json:"backend_binding_ref"`
}

type AgentHomes interface {
	// An empty reference with no error is an explicit unsupported response.
	CheckpointHome(context.Context, AgentHomeRequest) (string, error)
	DeleteHome(context.Context, string) error
}

// AgentHomeFailure is a reported backend failure. Protocol and connection
// errors are kept separate to avoid exposing transport details.
type AgentHomeFailure struct {
	TooLarge bool
	Message  string
}

func (e *AgentHomeFailure) Error() string { return "Agent Home capture failed" }
