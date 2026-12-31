package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"slices"
	"time"

	"github.com/langgenius/dify/go-api/internal/app/domain/archive"
)

const (
	deletingSource  = "/_DELETE_STARTED"
	deletedSource   = "/_DELETED"
	restoringSource = "/_RESTORE_STARTED"
	restoredSource  = "/_RESTORED"
)

func markerPrefix(row archive.CatalogEntry) (string, error) {
	return bundlePrefix(archive.WorkspaceMonth{Tenant: row.Tenant, Period: row.Period}, row.Bundle)
}

func (a ArchiveFiles) HistoryMarks(ctx context.Context, row archive.CatalogEntry) (archive.Marks, error) {
	prefix, err := markerPrefix(row)
	if err != nil {
		return archive.Marks{}, err
	}
	keys, err := a.Bundles.ListTree(ctx, prefix)
	if err != nil {
		return archive.Marks{}, err
	}
	if !slices.Contains(keys, prefix+"/manifest.json") {
		return archive.Marks{}, errArchiveData
	}
	return archive.Marks{Deleting: slices.Contains(keys, prefix+deletingSource), Deleted: slices.Contains(keys, prefix+deletedSource),
		Restoring: slices.Contains(keys, prefix+restoringSource), Restored: slices.Contains(keys, prefix+restoredSource)}, nil
}

func (a ArchiveFiles) mark(ctx context.Context, key string) error {
	content, err := json.Marshal(map[string]string{"created_at": archive.ISO(time.Now()) + "+00:00"})
	if err != nil {
		return err
	}
	err = a.Bundles.Create(ctx, key, content)
	if errors.Is(err, fs.ErrExist) {
		return nil
	}
	return err
}

func (a ArchiveFiles) StartChange(ctx context.Context, row archive.CatalogEntry, restore bool) error {
	prefix, err := markerPrefix(row)
	if err != nil {
		return err
	}
	if restore {
		return a.mark(ctx, prefix+restoringSource)
	}
	return a.mark(ctx, prefix+deletingSource)
}

// Keep the operation's own STARTED marker until all other objects agree.
// An interrupted restore must never leave only DELETE_STARTED behind.
func (a ArchiveFiles) FinishChange(ctx context.Context, row archive.CatalogEntry, restore bool) error {
	prefix, err := markerPrefix(row)
	if err != nil {
		return err
	}
	mark, remove := deletedSource, []string{restoredSource, deletingSource}
	want := archive.Marks{Deleted: true}
	if restore {
		mark, remove = restoredSource, []string{deletingSource, deletedSource, restoringSource}
		want = archive.Marks{Restored: true}
	}
	if err = a.mark(ctx, prefix+mark); err != nil {
		return err
	}
	for _, name := range remove {
		if err = a.Bundles.Remove(ctx, prefix+name); err != nil {
			return err
		}
	}
	actual, err := a.HistoryMarks(ctx, row)
	if err != nil {
		return err
	}
	if actual != want {
		return errArchiveStorage
	}
	return nil
}
