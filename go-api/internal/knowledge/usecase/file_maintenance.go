package usecase

import (
	"context"
	"fmt"
	"io/fs"
	"slices"
	"strings"

	"github.com/langgenius/dify/go-api/internal/platform/blob"
)

type ObjectRegistry interface {
	UnregisteredObjects(context.Context, []string) ([]string, error)
}

type StorageCleanup struct {
	Registry ObjectRegistry
	Objects  blob.Store
}

var cleanupRoots = []string{"image_files", "tools", "upload_files"}

// Complete the entire scan before allowing any deletion. In particular a
// partial listing or a symlink in any root invalidates the candidate list.
func (c StorageCleanup) Candidates(ctx context.Context) ([]string, error) {
	var candidates []string
	for _, root := range cleanupRoots {
		keys, err := c.Objects.ListTree(ctx, root)
		if err != nil {
			return nil, err
		}
		for _, k := range keys {
			if !strings.HasPrefix(k, root+"/") || !fs.ValidPath(k) || strings.ContainsAny(k, "\\\x00") {
				return nil, blob.ErrKey
			}
		}
		for batch := range slices.Chunk(keys, 1000) {
			unowned, err := c.Registry.UnregisteredObjects(ctx, batch)
			if err != nil {
				return nil, err
			}
			candidates = append(candidates, unowned...)
		}
	}
	slices.Sort(candidates)
	return slices.Compact(candidates), ctx.Err()
}

type ObjectCleanupResult struct{ Removed, Kept, Failed int }

// Writers must remain stopped from scan through removal. After operator
// confirmation the registry may only narrow the original deletion set.
func (c StorageCleanup) Remove(ctx context.Context, candidates []string) (result ObjectCleanupResult, err error) {
	if !slices.IsSorted(candidates) {
		return result, blob.ErrKey
	}
	var firstFailed string
	for _, key := range candidates {
		dir, _, _ := strings.Cut(key, "/")
		if !fs.ValidPath(key) || key == dir || !slices.Contains(cleanupRoots, dir) || strings.ContainsAny(key, "\\\x00") {
			return result, blob.ErrKey
		}
	}
	for batch := range slices.Chunk(candidates, 1000) {
		keys, err := c.Registry.UnregisteredObjects(ctx, batch)
		if err != nil {
			return result, err
		}
		for _, key := range keys {
			if _, ok := slices.BinarySearch(batch, key); !ok {
				return result, blob.ErrKey
			}
		}
		result.Kept += len(batch) - len(keys)
		for _, key := range keys {
			if err := ctx.Err(); err != nil {
				return result, err
			}
			if err := c.Objects.Remove(ctx, key); err != nil {
				if result.Failed == 0 {
					firstFailed = key
				}
				result.Failed++
				continue
			}
			result.Removed++
		}
	}
	if result.Failed > 0 {
		return result, fmt.Errorf("failed to remove %d unregistered storage objects, first failure %q", result.Failed, firstFailed)
	}
	return result, ctx.Err()
}
