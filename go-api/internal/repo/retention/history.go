// Package retention applies the operator's history window to whole batches.
// Billing I/O happens before the transaction that rechecks each candidate.
package retention

import (
	"context"
	"errors"
	"math/rand/v2"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/langgenius/dify/go-api/internal/commercial"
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
