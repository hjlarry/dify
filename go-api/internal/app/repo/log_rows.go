package repo

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func exportStamp(t *time.Time) pgtype.Timestamp {
	if t == nil {
		return pgtype.Timestamp{}
	}
	return pgtype.Timestamp{Time: t.UTC(), Valid: true}
}

// Only retry a read before any of its rows have reached the CSV visitor.
// A timed-out preview is an unknown count, never a zero count.
func exportRead[T any](ctx context.Context, preview bool, read func(context.Context) ([]T, error)) ([]T, error) {
	if preview {
		limited, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		defer cancel()
		rows, err := read(limited)
		if err != nil && ctx.Err() == nil && errors.Is(limited.Err(), context.DeadlineExceeded) {
			return nil, nil
		}
		return rows, err
	}
	for attempt := 0; ; attempt++ {
		rows, err := read(ctx)
		var pg *pgconn.PgError
		if err == nil || attempt >= 3 || !errors.As(err, &pg) || pg.Code != "40001" || !strings.Contains(strings.ToLower(pg.Message), "due to conflict with recovery") {
			return rows, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Second << attempt):
		}
	}
}

func (s *Store) WorkflowExport(ctx context.Context, sc domain.Scope, f domain.ExportFilters, visit domain.ExportVisitor) (*domain.ExportCounts, error) {
	cutoff := time.Now().UTC()
	p := sqlc.ExportWorkflowLogsParams{Tenant: sc.Tenant, App: sc.App, Preview: visit == nil, StartAt: exportStamp(f.Start), EndAt: exportStamp(f.End), Cutoff: exportStamp(&cutoff), CursorID: uuid.Nil.String(), Filtered: len(f.Users)+len(f.Accounts) > 0, Users: f.Users, Accounts: f.Accounts}
	if f.Keyword != nil {
		p.Keyword = *f.Keyword
		if id, err := uuid.Parse(p.Keyword); err == nil {
			p.Run = id.String()
		}
	}
	if f.Status != nil {
		p.Status = *f.Status
	}
	q := sqlc.New(s.Pool)
	counts := &domain.ExportCounts{}
	for {
		rows, err := exportRead(ctx, p.Preview, func(ctx context.Context) ([]sqlc.ExportWorkflowLogsRow, error) { return q.ExportWorkflowLogs(ctx, p) })
		if err != nil || len(rows) == 0 {
			return nil, err
		}
		if p.Preview {
			return &domain.ExportCounts{Rows: rows[0].Total, Logs: rows[0].Total}, nil
		}
		if rows[0].LogID == "" {
			return counts, nil
		}
		for _, row := range rows {
			if err = visit(domain.LogRow{Created: row.CreatedAt.Time, User: row.UserID, Account: row.AccountID, AccountName: row.AccountName, Run: row.RunID, Input: row.Inputs, Response: row.Outputs, Status: row.Status, Source: row.TriggerBy}); err != nil {
				return nil, err
			}
			counts.Rows++
			counts.Logs++
		}
		if len(rows) < 100 {
			return counts, nil
		}
		last := rows[len(rows)-1]
		p.CursorAt, p.CursorID = last.CreatedAt, last.LogID
	}
}
