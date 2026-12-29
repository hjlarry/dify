package repo

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func (s Runs) OutputSnapshot(ctx context.Context, p domain.Principal, run, node string) (domain.OutputSnapshot, error) {
	var out domain.OutputSnapshot
	if s.Pool == nil || !p.Valid() || p.Role != "account" || uuid.Validate(run) != nil {
		return out, domain.ErrNoRun
	}
	// A worker may finish between these statements. Never pair a completed
	// status with older output records, or a running status with newer ones.
	err := pgx.BeginTxFunc(ctx, s.Pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		header, err := q.WorkflowOutputHeader(ctx, sqlc.WorkflowOutputHeaderParams{Tenant: p.Tenant, App: p.App, RunID: run, Node: node})
		if err != nil {
			return noRow(err, domain.ErrNoRun)
		}
		out.Cursor = header.EventSeq
		out.Run, out.Status, out.Graph = header.RunID, header.Status, header.Graph
		if err = json.Unmarshal(header.Jobs, &out.Jobs); err != nil {
			return err
		}
		rows, err := q.WorkflowOutputRecords(ctx, sqlc.WorkflowOutputRecordsParams{Tenant: p.Tenant, App: p.App, RunID: run, Node: node})
		if err != nil {
			return err
		}
		out.Records = make(map[string]domain.OutputRecord, len(rows))
		for _, r := range rows {
			out.Records[r.NodeID] = domain.OutputRecord{Kind: r.NodeType, Title: r.Title, Status: r.Status, Outputs: r.Outputs, Metadata: r.Metadata, Started: r.CreatedAt.Time, Finished: r.FinishedAt.Time}
		}
		return nil
	})
	return out, err
}

func (s Runs) OutputChanges(ctx context.Context, p domain.Principal, run string, cursor int64) (domain.OutputChanges, error) {
	var changes domain.OutputChanges
	if s.Pool == nil || !p.Valid() || p.Role != "account" || uuid.Validate(run) != nil || cursor < 0 {
		return changes, domain.ErrNoRun
	}
	const batch = 128
	rows, err := sqlc.New(s.Pool).WorkflowOutputChanges(ctx, sqlc.WorkflowOutputChangesParams{Tenant: p.Tenant, App: p.App, RunID: run, AfterSeq: cursor, PageSize: batch})
	if err != nil {
		return changes, err
	}
	if len(rows) == 0 {
		return changes, domain.ErrNoRun
	}
	changes.Status, changes.Cursor = rows[0].Status, rows[0].EventSeq
	if len(rows) == batch && rows[batch-1].Seq < changes.Cursor {
		changes.Cursor, changes.More = rows[batch-1].Seq, true
	}
	for _, row := range rows {
		if row.NodeID != "" {
			changes.Nodes = append(changes.Nodes, row.NodeID)
		}
	}
	return changes, nil
}
