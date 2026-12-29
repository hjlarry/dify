package repo

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

// The transport is trusted, but a callback must still name exactly one live
// execution. The core-tools protocol does not send a message identifier.
func (s Store) AgentAccess(ctx context.Context, c domain.AgentCaller) (domain.AgentAccess, error) {
	var a domain.AgentAccess
	if !c.Valid() {
		return a, domain.ErrInvalid
	}
	q := sqlc.New(s.Pool)
	app, err := q.AgentCallbackApp(ctx, c.App)
	if errors.Is(err, pgx.ErrNoRows) {
		return a, domain.ErrAgentApp
	}
	if err != nil {
		return a, err
	}
	if app.Tenant != c.Tenant {
		return a, domain.ErrAgentTenant
	}
	a.Owner, a.Caller, a.Origin = c.Owner(app.Mode), c, c.Origin
	var config string
	switch {
	case app.Mode == "agent" && c.Workflow == "":
		rows, err := q.AgentMessageCaller(ctx, sqlc.AgentMessageCallerParams{Agent: c.Agent, Snapshot: c.Snapshot, App: c.App, Tenant: c.Tenant, ActorRole: c.Role, Actor: c.User, Conversation: c.Conversation})
		if err != nil {
			return a, err
		}
		if len(rows) != 1 {
			return a, run.ErrAgentBinding
		}
		row := rows[0]
		a.Task, a.Message, a.Participant, config = row.Task, row.MessageID, row.Participant, row.ConfigSnapshot
	case (app.Mode == "workflow" || app.Mode == "advanced-chat") && c.Workflow != "":
		row, err := q.AgentNodeCaller(ctx, sqlc.AgentNodeCallerParams{Agent: c.Agent, Snapshot: c.Snapshot, Tenant: c.Tenant, App: c.App, Workflow: c.Workflow, Execution: c.Execution, Node: c.Node, RunID: c.Run, ActorRole: c.Role, Actor: c.User, Conversation: c.Conversation})
		if err != nil {
			return a, noRow(err, run.ErrAgentBinding)
		}
		a.Task, a.Message, a.Participant, config = row.Task, row.MessageID, row.Participant, row.ConfigSnapshot
		a.Lease = row.Lease
	default:
		return a, run.ErrAgentBinding
	}
	a.Soul, err = run.ParseAgentSoul(config)
	return a, err
}

// AgentKnowledgeScope distinguishes missing datasets from empty datasets.
// Check every unique ID before issuing any search or recording usage.
func (s Store) AgentKnowledgeScope(ctx context.Context, tenant, app string, ids []string) error {
	q := sqlc.New(s.Pool)
	a, err := q.AgentCallbackApp(ctx, app)
	if err != nil {
		return noRow(err, domain.ErrAgentApp)
	}
	if a.Tenant != tenant {
		return domain.ErrAgentTenant
	}
	owners, err := q.AgentDatasetTenants(ctx, ids)
	if err != nil {
		return err
	}
	if len(owners) != len(ids) {
		return domain.ErrDatasetMissing
	}
	for _, owner := range owners {
		if owner != tenant {
			return domain.ErrDatasetTenant
		}
	}
	return nil
}
