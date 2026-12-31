package usecase

import (
	"context"
	"github.com/langgenius/dify/go-api/internal/app/domain/archive"
)

// ChangeBundle verifies the immutable objects under the same monthly
// lease as publishing, downloads and owner-initiated removal.
func (a Archiver) ChangeBundle(ctx context.Context, row archive.CatalogEntry, restore, dry bool) (archive.Action, error) {
	m := archive.WorkspaceMonth{Tenant: row.Tenant, Period: row.Period}
	var action archive.Action
	work := func(ctx context.Context, renew func() bool) error {
		entry, data, err := a.Files.ReadHistory(ctx, m, row.Bundle)
		if err != nil {
			return err
		}
		if entry.Tenant != row.Tenant || entry.Period != row.Period || entry.Ref != row.Ref || !sameMetrics(row.Bundle, entry) {
			return archive.ErrDrift
		}
		marks, err := a.Files.HistoryMarks(ctx, row)
		if err != nil {
			return err
		}
		c := archive.Change{CatalogEntry: row, IDs: entry.IDs, Data: data, Marks: marks, Restore: restore, Dry: dry}
		action, err = a.Store.ChangeHistory(ctx, c, func(ctx context.Context) error {
			return a.Files.StartChange(ctx, row, restore)
		}, renew)
		if err != nil || dry || action == archive.NoChange {
			return err
		}
		if !renew() {
			return errArchiveChanged
		}
		return a.Files.FinishChange(ctx, row, restore)
	}
	if dry {
		err := work(ctx, nil)
		return action, err
	}
	ok, err := a.Store.WithArchiveMonth(ctx, m, work)
	if err == nil && !ok {
		err = errArchiveChanged
	}
	return action, err
}

type HistoryOptions struct {
	Page              archive.Page
	Shards            int
	Restore, Dry, All bool
}

type HistoryReport struct {
	Pages, Bundles, Unchanged, Reconciled int
	Runs, Rows, Bytes                     int64
	After, PreviewAfter, Failed           string
}

// Maintain processes a catalog in keyset order. Only a committed bundle
// with all markers in place can advance the destructive resume cursor.
func (a Archiver) Maintain(ctx context.Context, o HistoryOptions) (HistoryReport, error) {
	p := o.Page
	r := HistoryReport{After: p.After}
	if !p.Valid() || p.Limit <= 0 || o.Restore && (o.All || o.Shards != 0) || (p.Shard == "") != (o.Shards == 0) {
		return r, archive.ErrScope
	}
	if o.Shards != 0 {
		if err := a.Store.CheckHistoryShards(ctx, p, o.Shards); err != nil {
			return r, err
		}
	}
	for {
		rows, err := a.Store.HistoryPage(ctx, p)
		if err != nil || len(rows) == 0 {
			return r, err
		}
		r.Pages++
		for _, row := range rows {
			action, err := a.ChangeBundle(ctx, row, o.Restore, o.Dry)
			if err != nil {
				r.Failed = row.CatalogID
				return r, err
			}
			switch action {
			case archive.NoChange:
				r.Unchanged++
			case archive.FinishMarkers:
				r.Reconciled++
			default:
				r.Runs += row.Runs
				r.Rows += row.Rows
				r.Bytes += row.Bytes
			}
			r.Bundles++
			p.After = row.CatalogID
			if o.Dry {
				r.PreviewAfter = p.After
			} else {
				r.After = p.After
			}
		}
		if !o.All {
			return r, nil
		}
	}
}
