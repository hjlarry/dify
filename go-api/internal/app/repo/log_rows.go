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
func exportRead[T any](ctx context.Context, preview bool, read func(context.Context) (T, error)) (T, error) {
	var empty T
	if preview {
		limited, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		defer cancel()
		rows, err := read(limited)
		if err != nil && ctx.Err() == nil && errors.Is(limited.Err(), context.DeadlineExceeded) {
			return empty, nil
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
			return empty, ctx.Err()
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

func (s *Store) ConversationExport(ctx context.Context, sc domain.Scope, mode string, f domain.ExportFilters, visit domain.ExportVisitor) (*domain.ExportCounts, error) {
	counts := &domain.ExportCounts{}
	if f.Annotation == "annotated" {
		return counts, nil
	}
	cutoff := time.Now().UTC()
	p := sqlc.ExportConversationLogsParams{
		Tenant: sc.Tenant, App: sc.App, Mode: mode, Preview: visit == nil,
		Filtered: len(f.Users)+len(f.Accounts) > 0, Users: f.Users, Accounts: f.Accounts,
		Created: f.Sort == "created_at" || f.Sort == "-created_at", StartAt: exportStamp(f.Start), EndAt: exportStamp(f.End),
		Cutoff: exportStamp(&cutoff), CursorID: uuid.Nil.String(),
	}
	if f.Keyword != nil {
		p.Keyword = *f.Keyword
	}
	q := sqlc.New(s.Pool)
	for {
		page, err := exportRead(ctx, p.Preview, func(ctx context.Context) ([]sqlc.ExportConversationLogsRow, error) {
			return q.ExportConversationLogs(ctx, p)
		})
		if err != nil || len(page) == 0 {
			return nil, err
		}
		if p.Preview {
			return &domain.ExportCounts{Logs: page[0].Total, Rows: page[0].Messages}, nil
		}
		if page[0].ID == "" {
			return counts, nil
		}
		messages := sqlc.ExportConversationMessagesParams{Tenant: p.Tenant, App: p.App, Mode: p.Mode, Cutoff: p.Cutoff, CursorID: uuid.Nil.String()}
		statuses := map[string]string{}
		for _, row := range page {
			if row.Matched {
				statuses[row.ID] = row.RunStatus
				messages.Ids = append(messages.Ids, row.ID)
				counts.Logs++
			}
		}
		if len(messages.Ids) > 0 {
			err = visitMessages(ctx, q, messages, statuses, counts, visit)
			if err != nil {
				return nil, err
			}
		}
		if len(page) < 500 {
			return counts, nil
		}
		last := page[len(page)-1]
		p.CursorAt, p.CursorID = last.CreatedAt, last.ID
	}
}

func visitMessages(ctx context.Context, q *sqlc.Queries, p sqlc.ExportConversationMessagesParams, statuses map[string]string, counts *domain.ExportCounts, visit domain.ExportVisitor) error {
	for {
		rows, err := exportRead(ctx, false, func(ctx context.Context) ([]sqlc.ExportConversationMessagesRow, error) {
			return q.ExportConversationMessages(ctx, p)
		})
		if err != nil {
			return err
		}
		for _, r := range rows {
			if err = visit(domain.LogRow{Created: r.CreatedAt.Time, Account: r.AccountID, AccountName: r.AccountName, User: r.UserID, Conversation: r.ConversationID, Message: r.MessageID, Input: r.Query, Response: r.Answer, Rating: r.Rating, Feedback: r.Feedback, Status: statuses[r.ConversationID]}); err != nil {
				return err
			}
			counts.Rows++
		}
		if len(rows) < 500 {
			return nil
		}
		last := rows[len(rows)-1]
		p.CursorAt, p.CursorID = last.CreatedAt, last.MessageID
	}
}
