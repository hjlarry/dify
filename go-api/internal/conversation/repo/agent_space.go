package repo

import (
	"context"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func (s Store) AgentSpaceOwner(ctx context.Context, c domain.AgentCaller) (run.AgentSoul, error) {
	if !c.Valid() {
		return run.AgentSoul{}, knowledge.ErrSpaceContext
	}
	raw, err := sqlc.New(s.Pool).AgentKnowledgeExecution(ctx, sqlc.AgentKnowledgeExecutionParams{App: c.App, Tenant: c.Tenant, Agent: c.Agent, Snapshot: c.Snapshot, Workflow: c.Workflow, Node: c.Node, ActorRole: c.Role, Actor: c.User})
	if err != nil {
		return run.AgentSoul{}, noRow(err, knowledge.ErrSpaceContext)
	}
	return run.ParseAgentSoul(raw)
}
