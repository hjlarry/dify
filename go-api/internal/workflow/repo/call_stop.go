package repo

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

// stopTree closes each child parent before enumerating its calls. Return
// the nonterminal range in breadth-first order while the rows are locked.
func stopTree(ctx context.Context, q *sqlc.Queries, frontier []lockedCall, reason string) ([]string, error) {
	affected := []string{}
	seen := map[string]bool{}
	for len(frontier) > 0 {
		var children []sqlc.AgentCallParentRun
		for _, c := range frontier {
			p, id := c.parent, c.row.ID.String()
			if seen[id] {
				continue
			}
			seen[id] = true
			if !c.row.TerminalAt.Valid {
				if err := expectOne(q.MarkAgentCallStopping(ctx, sqlc.MarkAgentCallStoppingParams{Tenant: p.Tenant, Launch: p.ID, CallID: id, Reason: reason})); err != nil {
					return nil, err
				}
				if c.row.Status == "queued" {
					if err := c.notExecuted(ctx, q, "stop_requested"); err != nil {
						return nil, err
					}
				}
				affected = append(affected, id)
			}
			rows, err := q.CloseChildCallParents(ctx, sqlc.CloseChildCallParentsParams{Tenant: p.Tenant, Root: p.Root, Actor: p.User, ActorRole: p.StoredRole(), CallID: id})
			if err != nil {
				return nil, err
			}
			children = append(children, rows...)
		}
		var err error
		frontier, err = branchCalls(ctx, q, children)
		if err != nil {
			return nil, err
		}
	}
	return affected, nil
}

func branchCalls(ctx context.Context, q *sqlc.Queries, rows []sqlc.AgentCallParentRun) ([]lockedCall, error) {
	slices.SortFunc(rows, func(a, b sqlc.AgentCallParentRun) int { return strings.Compare(a.ID.String(), b.ID.String()) })
	var calls []lockedCall
	for _, row := range rows {
		p, err := callParent(row)
		if err != nil {
			return nil, err
		}
		ids, err := q.ActiveBranchCalls(ctx, sqlc.ActiveBranchCallsParams{Tenant: p.Tenant, Root: p.Root, Launch: p.ID})
		if err != nil {
			return nil, err
		}
		for _, id := range ids {
			c, err := lockAgentCall(ctx, q, p, id)
			if err != nil {
				return nil, err
			}
			calls = append(calls, c)
		}
	}
	return calls, nil
}

func stopParentRows(ctx context.Context, q *sqlc.Queries, rows []sqlc.AgentCallParentRun, reason string) error {
	calls, err := branchCalls(ctx, q, rows)
	if err != nil {
		return err
	}
	_, err = stopTree(ctx, q, calls, reason)
	return err
}

func (s Runs) RequestCallStop(ctx context.Context, p domain.CallParent, id, reason string) ([]string, error) {
	if !domain.CallText(reason, 96) {
		return nil, domain.ErrCallText
	}
	var ids []string
	err := s.withCall(ctx, p, id, func(q *sqlc.Queries, c lockedCall) error {
		var err error
		ids, err = stopTree(ctx, q, []lockedCall{c}, reason)
		return err
	})
	if err != nil {
		return nil, err
	}
	return ids, nil
}

func (s Runs) StopCall(ctx context.Context, p domain.CallParent, id, reason string) error {
	_, err := s.RequestCallStop(ctx, p, id, reason)
	return err
}

func (s Runs) CloseCallParent(ctx context.Context, p domain.CallParent) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := lockCallWorkflow(ctx, q, p); err != nil && !errors.Is(err, domain.ErrCallInactive) {
			return err
		}
		row, err := q.LockAgentParent(ctx, p.ID)
		if err != nil {
			return noRow(err, domain.ErrCallUnavailable)
		}
		current, err := callParent(row)
		if err != nil {
			return err
		}
		// A callback can bind a native ID while the create response is lost.
		// Only cleanup accepts the original pre-bind registration.
		if p.Native == "" {
			p.Native = current.Native
		}
		if !sameCallOwner(p, current) {
			return domain.ErrCallUnavailable
		}
		if err = expectOne(q.CloseCallParent(ctx, sqlc.CloseCallParentParams{Tenant: p.Tenant, Root: p.Root, Launch: p.ID})); err != nil {
			return err
		}
		return stopParentRows(ctx, q, []sqlc.AgentCallParentRun{row}, "parent_closed")
	})
}

func closeWorkflowCalls(ctx context.Context, q *sqlc.Queries, tenant, app, run string) error {
	rows, err := q.CloseWorkflowCallParents(ctx, sqlc.CloseWorkflowCallParentsParams{Tenant: tenant, App: app, RunID: run})
	if err != nil {
		return err
	}
	return stopParentRows(ctx, q, rows, "workflow_ended")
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
		return stopParentRows(ctx, q, rows, "app_stopped")
	})
}

// CloseConversationCalls runs inside the conversation deletion transaction.
// Lock before soft deletion so a pending temporary allocation cannot take
// the conversation and the owning call in the reverse order.
func (s Runs) CloseConversationCalls(ctx context.Context, tx pgx.Tx, a domain.Principal, id string) error {
	q := sqlc.New(tx)
	if err := q.LockCallConversation(ctx, id); err != nil {
		return err
	}
	rows, err := q.CloseConversationCallParents(ctx, sqlc.CloseConversationCallParentsParams{Tenant: a.Tenant, App: a.App, ActorRole: a.StoredRole(), Actor: a.User, Conversation: id})
	if err != nil {
		return err
	}
	return stopParentRows(ctx, q, rows, "conversation_deleted")
}
