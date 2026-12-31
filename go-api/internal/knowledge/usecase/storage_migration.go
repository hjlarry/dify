package usecase

import (
	"context"
	"errors"
	"io/fs"
	"strings"

	"github.com/langgenius/dify/go-api/internal/platform/blob"
)

type StorageMigration struct {
	Source            blob.Store
	Target            blob.MigrationTarget
	DryRun, Overwrite bool
}

type StorageMigrationReport struct {
	Total, Copied, Skipped int
	Failed                 []string
	UploadKeys             []string
}

// Collect the complete list before writing, including when source and
// destination live in the same bucket. Overlapping prefixes copy once.
func (m StorageMigration) Copy(ctx context.Context, paths []string) (out StorageMigrationReport, err error) {
	if len(paths) == 0 {
		paths = []string{"privkeys", "upload_files", "image_files", "tools", "website_files", "keyword_files", "ops_trace"}
	}
	var keys []string
	uploads := map[string]bool{}
	for _, prefix := range paths {
		prefix = strings.TrimSuffix(prefix, "/")
		if !fs.ValidPath(prefix) || prefix == "." || strings.ContainsAny(prefix, "\\\x00") {
			return out, blob.ErrKey
		}
		files, err := m.Source.ListTree(ctx, prefix)
		if err != nil {
			return out, err
		}
		for _, key := range files {
			if !strings.HasPrefix(key, prefix+"/") || !fs.ValidPath(key) || strings.ContainsAny(key, "\\\x00") {
				return out, blob.ErrKey
			}
			if _, ok := uploads[key]; !ok {
				keys = append(keys, key)
			}
			// Only the upload_files root authorizes storage_type changes.
			uploads[key] = uploads[key] || prefix == "upload_files"
		}
	}
	out.Total = len(keys)
	for _, key := range keys {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		if !m.Overwrite {
			_, err := m.Target.Size(ctx, key)
			if err == nil {
				out.Skipped++
				continue
			}
			if !errors.Is(err, fs.ErrNotExist) {
				out.Failed = append(out.Failed, key)
				continue
			}
		}
		if !m.DryRun {
			if err := blob.CopyVerified(ctx, m.Source, m.Target, key, m.Overwrite); err != nil {
				if !m.Overwrite && errors.Is(err, fs.ErrExist) {
					out.Skipped++
					continue
				}
				out.Failed = append(out.Failed, key)
				continue
			}
			if uploads[key] {
				out.UploadKeys = append(out.UploadKeys, key)
			}
		}
		out.Copied++
	}
	return out, ctx.Err()
}
