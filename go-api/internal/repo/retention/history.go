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

func (c cursor) page(ctx context.Context, q *sqlc.Queries, kind commercial.HistoryKind, workflows []string) ([]candidate, error) {
	if kind == commercial.WorkflowHistory {
		rows, err := q.ExpiredRuns(ctx, sqlc.ExpiredRunsParams{WorkflowIds: workflows, StartAt: c.StartAt, BeforeAt: c.BeforeAt, CursorAt: c.CursorAt, CursorID: c.CursorID, Batch: c.Batch})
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

func (h History) clean(ctx context.Context, kind commercial.HistoryKind, precise *runLogScope) (Result, error) {
	var r Result
	if err := h.validate(); err != nil {
		return r, err
	}
	var workflows []string
	if precise != nil {
		workflows = precise.ids
	}
	var failures int
	var first error
	q := sqlc.New(h.Pool)
	scan := cursor{StartAt: stamp(h.Start), BeforeAt: stamp(h.Before), CursorAt: stamp(h.Start.Add(-time.Microsecond)), CursorID: uuid.Nil.String(), Batch: h.Batch}
	for {
		rows, err := scan.page(ctx, q, kind, workflows)
		if err != nil {
			return r, err
		}
		if len(rows) == 0 {
			return r, first
		}
		last := rows[len(rows)-1]
		scan.CursorAt, scan.CursorID = last.CreatedAt, last.ID
		r.Scanned += int64(len(rows))
		selected := rows
		if precise == nil {
			tenants := make([]string, len(rows))
			for i, row := range rows {
				tenants[i] = row.Tenant
			}
			allowed, err := h.Policy.Eligible(ctx, kind, tenants, time.Now())
			if err != nil {
				return r, err
			}
			selected = rows[:0]
			for _, row := range rows {
				if allowed[row.Tenant] {
					selected = append(selected, row)
				}
			}
		}
		if len(selected) == 0 {
			continue
		}
		n, err := h.purgePage(ctx, kind, precise, selected)
		if err != nil {
			if precise == nil || ctx.Err() != nil {
				return r, err
			}
			if first == nil {
				first = err
			}
			failures++
			if failures >= 3 {
				return r, first
			}
			// The reference cursor has already advanced. Leave this failed
			// page intact for the next sweep and back off before the next page.
			select {
			case <-ctx.Done():
				return r, ctx.Err()
			case <-time.After(time.Duration(failures) * 5 * time.Minute):
			}
			continue
		}
		failures = 0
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

func (h History) purgePage(ctx context.Context, kind commercial.HistoryKind, precise *runLogScope, selected []candidate) (int64, error) {
	raw, err := json.Marshal(selected)
	if err != nil {
		return 0, err
	}
	var n int64
	err = pgx.BeginFunc(ctx, h.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		var ids []string
		var err error
		if kind == commercial.WorkflowHistory {
			var workflows []string
			if precise != nil {
				workflows = precise.ids
			}
			ids, err = q.LockExpiredRuns(ctx, sqlc.LockExpiredRunsParams{WorkflowIds: workflows, Candidates: raw, StartAt: stamp(h.Start), BeforeAt: stamp(h.Before)})
		} else {
			ids, err = q.LockExpiredMessages(ctx, sqlc.LockExpiredMessagesParams{Candidates: raw, StartAt: stamp(h.Start), BeforeAt: stamp(h.Before)})
		}
		if err != nil {
			return err
		}
		n = int64(len(ids))
		if h.DryRun || n == 0 {
			return nil
		}
		if precise != nil {
			if err = purgeRunMessages(ctx, q, ids); err != nil {
				return err
			}
		}
		if kind == commercial.WorkflowHistory {
			return purgeRuns(ctx, q, ids)
		}
		return purgeMessages(ctx, q, ids)
	})

	return n, err
}
