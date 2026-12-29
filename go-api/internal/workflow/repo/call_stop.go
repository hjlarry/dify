package repo

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

// Child admission locks its immediate parent. Close that parent before
// enumerating the next level, even if the owning call is already terminal.
func stopBranch(ctx context.Context, q *sqlc.Queries, c lockedCall, reason string, seen map[string]bool) error {
	p, id := c.parent, c.row.ID.String()
	if seen[id] {
		return domain.ErrCallUnavailable
	}
	seen[id] = true
	if !c.row.TerminalAt.Valid {
		if err := expectOne(q.MarkAgentCallStopping(ctx, sqlc.MarkAgentCallStoppingParams{Tenant: p.Tenant, Launch: p.ID, CallID: id, Reason: reason})); err != nil {
			return err
		}
		if c.row.Status == "queued" {
			if err := c.notExecuted(ctx, q, "stop_requested"); err != nil {
				return err
			}
		}
	}
	rows, err := q.CloseChildCallParents(ctx, sqlc.CloseChildCallParentsParams{Tenant: p.Tenant, Root: p.Root, Actor: p.User, ActorRole: p.StoredRole(), CallID: id})
	if err != nil {
		return err
	}
	return stopParentRows(ctx, q, rows, reason, seen)
}

func stopParentRows(ctx context.Context, q *sqlc.Queries, rows []sqlc.AgentCallParentRun, reason string, seen map[string]bool) error {
	for _, r := range rows {
		p, err := callParent(r)
		if err != nil {
			return err
		}
		if err = stopOwnedCalls(ctx, q, p, reason, seen); err != nil {
			return err
		}
	}
	return nil
}

func stopOwnedCalls(ctx context.Context, q *sqlc.Queries, p domain.CallParent, reason string, seen map[string]bool) error {
	ids, err := q.ActiveBranchCalls(ctx, sqlc.ActiveBranchCallsParams{Tenant: p.Tenant, Root: p.Root, Launch: p.ID})
	if err != nil {
		return err
	}
	for _, id := range ids {
		c, err := lockAgentCall(ctx, q, p, id)
		if err != nil {
			return err
		}
		if err = stopBranch(ctx, q, c, reason, seen); err != nil {
			return err
		}
	}
	return nil
}

func (s Runs) StopCall(ctx context.Context, p domain.CallParent, id, reason string) error {
	if !domain.CallText(reason, 96) {
		return domain.ErrCallText
	}
	return s.withCall(ctx, p, id, func(q *sqlc.Queries, c lockedCall) error {
		return stopBranch(ctx, q, c, reason, map[string]bool{})
	})
}

func (s Runs) CloseCallParent(ctx context.Context, p domain.CallParent) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := lockCallWorkflow(ctx, q, p); err != nil && !errors.Is(err, domain.ErrCallInactive) {
			return err
		}
		// A callback can bind a native ID while the create response is lost.
		// Only cleanup accepts the original pre-bind registration.
		if p.Native == "" {
			bound, err := lockParent(ctx, q, p.ID)
			if err != nil {
				return err
			}
			p.Native = bound.Native
		}
		current, err := lockCallOwner(ctx, q, p)
		if err != nil {
			return err
		}
		if err = expectOne(q.CloseCallParent(ctx, sqlc.CloseCallParentParams{Tenant: p.Tenant, Root: p.Root, Launch: p.ID})); err != nil {
			return err
		}
		return stopOwnedCalls(ctx, q, current, "parent_closed", map[string]bool{})
	})
}

func closeWorkflowCalls(ctx context.Context, q *sqlc.Queries, tenant, app, run string) error {
	rows, err := q.CloseWorkflowCallParents(ctx, sqlc.CloseWorkflowCallParentsParams{Tenant: tenant, App: app, RunID: run})
	if err != nil {
		return err
	}
	return stopParentRows(ctx, q, rows, "workflow_ended", map[string]bool{})
}

func (s Runs) CloseAgentTask(ctx context.Context, a domain.Principal, task string) error {
	if !a.Valid() || !domain.CallUUID(task) {
		return domain.ErrCallUnavailable
	}
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		rows, err := q.CloseTaskCallParents(ctx, sqlc.CloseTaskCallParentsParams{Tenant: a.Tenant, App: a.App, Task: task, ActorRole: a.StoredRole(), Actor: a.User})
		if err != nil {
			return err
		}
		return stopParentRows(ctx, q, rows, "app_stopped", map[string]bool{})
	})
}
