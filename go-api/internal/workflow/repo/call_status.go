package repo

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

// Keep admission, cursor checks and the records they authorize on one snapshot.
func (s Runs) callLogSnapshot(ctx context.Context, p domain.Principal, read func(*sqlc.Queries) error) error {
	if s.Pool == nil || !p.Valid() || p.Role != "account" {
		return domain.ErrNoRun
	}
	return pgx.BeginTxFunc(ctx, s.Pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		return noRow(read(sqlc.New(tx)), domain.ErrNoRun)
	})
}

func (s Runs) WorkflowCallNodes(ctx context.Context, p domain.Principal, mode, run string) ([]domain.WorkflowCallNode, error) {
	if uuid.Validate(run) != nil {
		return nil, domain.ErrNoRun
	}
	var nodes []domain.WorkflowCallNode
	err := s.callLogSnapshot(ctx, p, func(q *sqlc.Queries) error {
		source, err := q.VisibleWorkflowCallRun(ctx, sqlc.VisibleWorkflowCallRunParams{Tenant: p.Tenant, App: p.App, Run: run, Mode: mode})
		if err != nil {
			return err
		}
		rows, err := q.WorkflowCallNodes(ctx, sqlc.WorkflowCallNodesParams{Tenant: p.Tenant, App: p.App, Run: run, Workflow: source.Workflow, Actor: source.Actor, ActorRole: source.ActorRole, Kind: source.Kind})
		if err != nil {
			return err
		}
		nodes = make([]domain.WorkflowCallNode, len(rows))
		for i, r := range rows {
			nodes[i] = domain.WorkflowCallNode{Execution: r.Execution, Node: r.NodeID, Title: r.Title}
		}
		return nil
	})
	return nodes, err
}

func callLogTime(ts pgtype.Timestamp) *string {
	if !ts.Valid {
		return nil
	}
	layout := "2006-01-02T15:04:05Z"
	if ts.Time.Nanosecond() != 0 {
		layout = "2006-01-02T15:04:05.000000Z"
	}
	value := ts.Time.UTC().Format(layout)
	return &value
}

func (s Runs) PreviewCallStatuses(ctx context.Context, p domain.Principal, mode, run, cursor string, limit int) (domain.CallStatusPage, error) {
	var page domain.CallStatusPage
	if uuid.Validate(run) != nil || limit < 1 || limit > 100 || (cursor != "" && uuid.Validate(cursor) != nil) {
		return page, domain.ErrNoRun
	}
	kind := "workflow"
	if mode == "advanced-chat" {
		kind = "chat"
	} else if mode != "workflow" {
		return page, domain.ErrNoRun
	}
	err := s.callLogSnapshot(ctx, p, func(q *sqlc.Queries) error {
		workflow, err := q.DraftCallWorkflow(ctx, sqlc.DraftCallWorkflowParams{Tenant: p.Tenant, App: p.App, Account: p.User, Run: run, WorkflowType: kind})
		if err != nil {
			return err
		}
		// Read inclusively so the cursor must still belong to this exact scope.
		fetch := limit + 1
		if cursor != "" {
			fetch++
		}
		rows, err := q.WorkflowPreviewCalls(ctx, sqlc.WorkflowPreviewCallsParams{Tenant: p.Tenant, App: p.App, Account: p.User, Run: run, Workflow: workflow, CursorID: cursor, FetchCount: int32(fetch)})
		if err != nil {
			return err
		}
		if cursor != "" {
			if len(rows) == 0 || rows[0].CallID != cursor {
				return domain.ErrNoRun
			}
			rows = rows[1:]
		}
		page.Run = run
		page.Items = make([]domain.PreviewCallStatus, min(limit, len(rows)))
		for i := range page.Items {
			r := rows[i]
			if r.Status == "stopped" && !r.StopConfirmedAt.Valid {
				r.Status = "stop_unconfirmed"
			}
			page.Items[i] = domain.PreviewCallStatus{Call: r.CallID, Node: r.NodeID, Execution: r.Execution, Graph: r.GraphID, Status: r.Status, Requested: callLogTime(r.StopRequestedAt), Confirmed: callLogTime(r.StopConfirmedAt), Terminal: callLogTime(r.TerminalAt)}
		}
		if len(rows) > limit {
			page.Next = &page.Items[limit-1].Call
		}
		return nil
	})
	return page, err
}
