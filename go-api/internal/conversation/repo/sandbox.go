package repo

import (
	"context"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func (s Store) SandboxBinding(ctx context.Context, c domain.SandboxCaller) (domain.SandboxBinding, error) {
	var b domain.SandboxBinding
	if c.Role != "account" || c.User == "" || c.App == "" || c.Tenant == "" {
		return b, run.ErrAgentBinding
	}
	q := sqlc.New(s.Pool)
	if c.Agent != "" {
		if c.Run != "" || uuid.Validate(c.CallerID) != nil {
			return b, run.ErrAgentBinding
		}
		row, err := q.ConsoleAgentSandbox(ctx, sqlc.ConsoleAgentSandboxParams{Tenant: c.Tenant, App: c.App, Account: c.User, Agent: c.Agent, CallerType: c.CallerType, CallerID: c.CallerID})
		if err != nil {
			return b, noRow(err, run.ErrAgentBinding)
		}
		b = domain.SandboxBinding{Agent: row.AgentID, Version: row.VersionID, Kind: row.VersionKind, Ref: row.BindingRef}
	} else {
		if uuid.Validate(c.Run) != nil || c.Node == "" || uuid.Validate(c.Execution) != nil {
			return b, run.ErrAgentBinding
		}
		row, err := q.ConsoleWorkflowSandbox(ctx, sqlc.ConsoleWorkflowSandboxParams{Tenant: c.Tenant, App: c.App, RunID: c.Run, Node: c.Node, Execution: c.Execution})
		if err != nil {
			return b, noRow(err, run.ErrAgentBinding)
		}
		if !c.OwnsWorkspace(row.ProcessData, row.ConversationID, run.AgentWorkspace{OwnerType: row.OwnerType, OwnerID: row.OwnerID, Key: row.ScopeKey}) {
			return b, run.ErrAgentBinding
		}
		b = domain.SandboxBinding{Agent: row.AgentID, Version: row.VersionID, Kind: row.VersionKind, Ref: row.BindingRef}
	}
	if b.Ref == "" {
		return b, run.ErrAgentBinding
	}
	return b, nil
}
