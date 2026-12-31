package retention

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (h History) CleanMessages(ctx context.Context) (Result, error) {
	var r Result
	if err := h.validate(); err != nil {
		return r, err
	}
	q := sqlc.New(h.Pool)
	scan := sqlc.ExpiredMessagesParams{StartAt: stamp(h.Start), BeforeAt: stamp(h.Before), CursorAt: stamp(h.Start.Add(-time.Microsecond)), CursorID: uuid.Nil.String(), Batch: h.Batch}
	for {
		rows, err := q.ExpiredMessages(ctx, scan)
		if err != nil || len(rows) == 0 {
			return r, err
		}
		last := rows[len(rows)-1]
		scan.CursorAt, scan.CursorID = last.CreatedAt, last.ID
		r.Scanned += int64(len(rows))
		tenants := make([]string, len(rows))
		for i, row := range rows {
			tenants[i] = row.Tenant
		}
		allowed, err := h.Policy.Eligible(ctx, commercial.MessageHistory, tenants, time.Now())
		if err != nil {
			return r, err
		}
		selected := rows[:0]
		for _, row := range rows {
			if allowed[row.Tenant] {
				selected = append(selected, row)
			}
		}
		if len(selected) == 0 {
			continue
		}
		raw, err := json.Marshal(selected)
		if err != nil {
			return r, err
		}
		var n int64
		err = pgx.BeginFunc(ctx, h.Pool, func(tx pgx.Tx) error {
			q := sqlc.New(tx)
			ids, err := q.LockExpiredMessages(ctx, sqlc.LockExpiredMessagesParams{Candidates: raw, StartAt: scan.StartAt, BeforeAt: scan.BeforeAt})
			if err != nil {
				return err
			}
			n = int64(len(ids))
			if h.DryRun || n == 0 {
				return nil
			}
			return purgeMessages(ctx, q, ids)
		})
		if err != nil {
			return r, err
		}
		r.Eligible += n
		if !h.DryRun {
			r.Deleted += n
		}
		if n > 0 {
			if err = h.wait(ctx); err != nil {
				return r, err
			}
		}
	}
}

func purgeMessages(ctx context.Context, q *sqlc.Queries, ids []string) error {
	n, err := q.PurgeExpiredMessages(ctx, ids)
	if err == nil && n != int64(len(ids)) {
		return errors.New("message cleanup lost a locked row")
	}
	return err
}
