package adapter

import (
	"context"
	"slices"
	"strings"

	"github.com/langgenius/dify/go-api/internal/app/domain/archive"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
)

// Purge deletes only the claimed bundles. The caller holds the month lease
// until all temporary downloads are gone and the catalog update commits.
func (a ArchiveFiles) Purge(ctx context.Context, m archive.WorkspaceMonth, rows []archive.Bundle, check func() error) error {
	if a.Bundles == nil || a.Exports == nil {
		return errArchiveStorage
	}
	if len(rows) == 0 {
		return errArchiveScope
	}
	for _, row := range rows {
		if row.Deletion != archive.Processing {
			return errArchiveScope
		}
		prefix, err := bundlePrefix(m, row)
		if err != nil {
			return err
		}
		keys, err := a.Bundles.ListTree(ctx, prefix)
		if err != nil {
			return err
		}
		manifest := prefix + "/manifest.json"
		if slices.Contains(keys, manifest) {
			if _, err := a.manifest(ctx, m, row); err != nil {
				return err
			}
		}
		if err := removeArchiveObjects(ctx, a.Bundles, prefix, keys, manifest, check); err != nil {
			return err
		}
	}
	dir := strings.TrimSuffix(m.DownloadPrefix(m.Tenant), "/")
	keys, err := a.Exports.ListTree(ctx, dir)
	if err != nil {
		return err
	}
	return removeArchiveObjects(ctx, a.Exports, dir, keys, "", check)
}

// Preserve the identity manifest across interrupted attempts. A successful
// DeleteObject response alone is insufficient for retiring the catalog row.
func removeArchiveObjects(ctx context.Context, s blob.Store, dir string, keys []string, manifest string, check func() error) error {
	for _, key := range keys {
		if !strings.HasPrefix(key, dir+"/") {
			return errArchiveScope
		}
	}
	for _, key := range keys {
		if key == manifest {
			continue
		}
		if err := check(); err != nil {
			return err
		}
		if err := s.Remove(ctx, key); err != nil {
			return err
		}
	}
	remaining, err := s.ListTree(ctx, dir)
	if err != nil {
		return err
	}
	if len(remaining) == 0 {
		return nil
	}
	if manifest == "" || len(remaining) != 1 || remaining[0] != manifest {
		return errArchiveData
	}
	if err := check(); err != nil {
		return err
	}
	if err := s.Remove(ctx, manifest); err != nil {
		return err
	}
	remaining, err = s.ListTree(ctx, dir)
	if err != nil {
		return err
	}
	if len(remaining) > 0 {
		return errArchiveData
	}
	return nil
}
