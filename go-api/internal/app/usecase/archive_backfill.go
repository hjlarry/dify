package usecase

import (
	"context"
	"fmt"
	"github.com/langgenius/dify/go-api/internal/app/domain/archive"
)

type BackfillReport struct {
	Found, Processed, Upserted, Failed int
	Runs, Rows, Bytes                  int64
}

// Backfill mirrors manifest metadata only. It never repairs object
// storage or processes unlisted bundles as a side effect of a limit.
func (a Archiver) Backfill(ctx context.Context, f archive.Backfill) (BackfillReport, error) {
	var r BackfillReport
	rows, err := a.Files.FindHistory(ctx, f)
	if err != nil {
		return r, err
	}
	r.Found = len(rows)
	if f.Limit > 0 && len(rows) > f.Limit {
		rows = rows[:f.Limit]
	}
	var first error
	for _, row := range rows {
		if err := ctx.Err(); err != nil {
			return r, err
		}
		m := archive.WorkspaceMonth{Tenant: row.Tenant, Period: row.Period}
		work := func(ctx context.Context, renew func() bool) error {
			e, err := a.Files.InspectHistory(ctx, row)
			if err != nil {
				return err
			}
			if e.Ref != row.Ref || e.Period != row.Period || e.Tenant != row.Tenant || !f.Includes(m) {
				return archive.ErrScope
			}
			r.Processed++
			r.Runs += e.Runs
			r.Rows += e.Rows
			r.Bytes += e.Bytes
			if f.Dry {
				return nil
			}
			if !renew() {
				return errArchiveChanged
			}
			if err = a.Store.RegisterArchive(ctx, e); err != nil {
				return err
			}
			r.Upserted++
			return nil
		}
		if f.Dry {
			err = work(ctx, nil)
		} else {
			var ok bool
			ok, err = a.Store.WithArchiveMonth(ctx, m, work)
			if err == nil && !ok {
				err = errArchiveChanged
			}
		}
		if err != nil {
			if first == nil {
				first = fmt.Errorf("backfill tenant %s month %s shard %s bundle %s: %w", m.Tenant, m.Period, row.Shard, row.Ref.Bundle, err)
			}
			r.Failed++
		}
	}
	return r, first
}
