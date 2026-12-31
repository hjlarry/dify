// Package retention applies the operator's history window to whole batches.
// Billing I/O happens before the transaction that rechecks each candidate.
package retention

import (
	"context"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

type History struct {
	Pool          *pgxpool.Pool
	Policy        commercial.HistoryPolicy
	Start, Before time.Time
	Batch         int32
	MaxInterval   time.Duration
	DryRun        bool
}

type Result struct {
	Scanned, Eligible, Deleted int64
}

func (h History) validate() error {
	if h.Batch < 1 || h.MaxInterval < 0 || h.Before.IsZero() || !h.Before.After(h.Start) {
		return errors.New("invalid history cleanup window or batch size")
	}
	return nil
}

func (h History) wait(ctx context.Context) error {
	if h.MaxInterval == 0 || h.DryRun {
		return ctx.Err()
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(rand.N(h.MaxInterval)):
		return nil
	}
}

func stamp(t time.Time) pgtype.Timestamp {
	return pgtype.Timestamp{Time: t.UTC(), Valid: true}
}

// Both histories use the same stable time/id cursor, including when a page
// contains only protected tenants or rows held by a concurrent worker.
type candidate struct {
	ID        string           `json:"id"`
	App       string           `json:"app"`
	Tenant    string           `json:"tenant"`
	CreatedAt pgtype.Timestamp `json:"-"`
}

type cursor struct {
	StartAt, BeforeAt, CursorAt pgtype.Timestamp
	CursorID                    string
	Batch                       int32
}

func (c cursor) page(ctx context.Context, q *sqlc.Queries, kind commercial.HistoryKind) ([]candidate, error) {
	if kind == commercial.WorkflowHistory {
		rows, err := q.ExpiredRuns(ctx, sqlc.ExpiredRunsParams(c))
		out := make([]candidate, len(rows))
		for i, row := range rows {
			out[i] = candidate(row)
		}
		return out, err
	}
	rows, err := q.ExpiredMessages(ctx, sqlc.ExpiredMessagesParams(c))
	out := make([]candidate, len(rows))
	for i, row := range rows {
		out[i] = candidate(row)
	}
	return out, err
}

func (h History) clean(ctx context.Context, kind commercial.HistoryKind) (Result, error) {
	var r Result
	if err := h.validate(); err != nil {
		return r, err
	}
	q := sqlc.New(h.Pool)
	scan := cursor{StartAt: stamp(h.Start), BeforeAt: stamp(h.Before), CursorAt: stamp(h.Start.Add(-time.Microsecond)), CursorID: uuid.Nil.String(), Batch: h.Batch}
	for {
		rows, err := scan.page(ctx, q, kind)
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
		allowed, err := h.Policy.Eligible(ctx, kind, tenants, time.Now())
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
			var ids []string
			var err error
			if kind == commercial.WorkflowHistory {
				ids, err = q.LockExpiredRuns(ctx, sqlc.LockExpiredRunsParams{Candidates: raw, StartAt: scan.StartAt, BeforeAt: scan.BeforeAt})
			} else {
				ids, err = q.LockExpiredMessages(ctx, sqlc.LockExpiredMessagesParams{Candidates: raw, StartAt: scan.StartAt, BeforeAt: scan.BeforeAt})
			}
			if err != nil {
				return err
			}
			n = int64(len(ids))
			if h.DryRun || n == 0 {
				return nil
			}
			if kind == commercial.WorkflowHistory {
				return purgeRuns(ctx, q, ids)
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
