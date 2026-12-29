package repo

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func callbackApp(ctx context.Context, q *sqlc.Queries, tenant, app string) (string, error) {
	mode, err := q.AgentCallbackApp(ctx, sqlc.AgentCallbackAppParams{Tenant: tenant, App: app})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", domain.ErrAgentApp
	}
	if err == nil && mode == "" {
		return "", domain.ErrAgentTenant
	}
	return mode, err
}

// The transport is trusted, but a callback must still name exactly one live
// execution. The core-tools protocol does not send a message identifier.
func (s Store) AgentAccess(ctx context.Context, c domain.AgentCaller) (domain.AgentAccess, error) {
	var a domain.AgentAccess
	if !c.Valid() {
		return a, domain.ErrInvalid
	}
	q := sqlc.New(s.Pool)
	mode, err := callbackApp(ctx, q, c.Tenant, c.App)
	if err != nil {
		return a, err
	}
	a.Owner, a.Caller, a.Origin = c.Owner(mode), c, c.Origin
	var config string
	switch {
	case mode == "agent" && c.Draft():
		row, err := debugCaller(ctx, q, c, true)
		if err != nil {
			return a, err
		}
		a.Task, a.Message, a.Participant, config = row.Task, row.MessageID, row.Participant, row.ConfigSnapshot
	case mode == "agent" && c.Workflow == "":
		rows, err := q.AgentMessageCaller(ctx, sqlc.AgentMessageCallerParams{Agent: c.Agent, Snapshot: c.Snapshot, App: c.App, Tenant: c.Tenant, ActorRole: c.Role, Actor: c.User, Conversation: c.Conversation})
		if err != nil {
			return a, err
		}
		if len(rows) != 1 {
			return a, run.ErrAgentBinding
		}
		row := rows[0]
		a.Task, a.Message, a.Participant, config = row.Task, row.MessageID, row.Participant, row.ConfigSnapshot
	case (mode == "workflow" || mode == "advanced-chat") && c.Workflow != "":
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
	if _, err := callbackApp(ctx, q, tenant, app); err != nil {
		return err
	}
	counts, err := q.AgentDatasetScope(ctx, sqlc.AgentDatasetScopeParams{Tenant: tenant, Datasets: ids})
	if err != nil {
		return err
	}
	if counts.Found != int64(len(ids)) {
		return domain.ErrDatasetMissing
	}
	if counts.Owned != counts.Found {
		return domain.ErrDatasetTenant
	}
	return nil
}

func debugCaller(ctx context.Context, q *sqlc.Queries, c domain.AgentCaller, live bool) (sqlc.AgentDebugCallerRow, error) {
	rows, err := q.AgentDebugCaller(ctx, sqlc.AgentDebugCallerParams{Tenant: c.Tenant, Agent: c.Agent, App: c.App, Actor: c.User, Conversation: c.Conversation, Kind: c.Kind, Version: c.Snapshot, RequireLive: live})
	if err != nil {
		return sqlc.AgentDebugCallerRow{}, err
	}
	if len(rows) != 1 {
		return sqlc.AgentDebugCallerRow{}, run.ErrAgentBinding
	}
	return rows[0], nil
}
