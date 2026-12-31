package usecase

import (
	"context"
	"slices"

	"github.com/langgenius/dify/go-api/internal/app/domain/archive"
)

// ChangeLegacy handles the single-run V1 command. Verify the optional
// tenant constraint before touching storage or acquiring a lease.
func (a Archiver) ChangeLegacy(ctx context.Context, id string, tenants []string, restore, dry bool) (int64, error) {
	r, err := a.Store.LegacyHistory(ctx, id)
	if err != nil {
		return 0, err
	}
	if len(tenants) > 0 && !slices.Contains(tenants, r.Tenant) {
		return 0, archive.ErrScope
	}
	var rows int64
	work := func(ctx context.Context, renew func() bool) error {
		data, err := a.Files.ReadLegacyHistory(ctx, r)
		if err != nil {
			return err
		}
		rows, err = a.Store.ChangeLegacyHistory(ctx, r, data, restore, dry, renew)
		return err
	}
	if dry {
		err := work(ctx, nil)
		return rows, err
	}
	ok, err := a.Store.WithArchiveMonth(ctx, r.Month(), work)
	if err == nil && !ok {
		err = errArchiveChanged
	}
	return rows, err
}
