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
