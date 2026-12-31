package usecase_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"testing"

	"github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
)

type cleanupObjects struct {
	blob.Store
	queries int
	removed []string
	invalid bool
}

func (s *cleanupObjects) ListTree(_ context.Context, root string) ([]string, error) {
	if root != "tools" {
		return nil, nil
	}
	keys := make([]string, 2002)
	for i := range keys {
		keys[i] = fmt.Sprintf("tools/%04d", i)
	}
	return keys, nil
}

func (s *cleanupObjects) Remove(_ context.Context, k string) error {
	if k == "tools/1001" {
		return fs.ErrPermission
	}
	s.removed = append(s.removed, k)
	return nil
}

func (s *cleanupObjects) UnregisteredObjects(_ context.Context, keys []string) ([]string, error) {
	if s.invalid {
		return []string{"private_keys/test"}, nil
	}
	s.queries++
	if len(keys) > 1000 {
		return nil, fs.ErrInvalid
	}
	if s.queries == 5 {
		return keys[1:], nil
	}
	return keys, nil
}

func TestStorageCleanupBatches(t *testing.T) {
	ctx := t.Context()
	s := &cleanupObjects{}
	job := usecase.StorageCleanup{Registry: s, Objects: s}
	keys, err := job.Candidates(ctx)
	if err != nil || len(keys) != 2002 || s.queries != 3 {
		t.Fatal(len(keys), s.queries, err)
	}
	got, err := job.Remove(ctx, keys)
	if err == nil || s.queries != 6 || got.Kept != 1 || got.Failed != 1 || got.Removed != 2000 || len(s.removed) != 2000 || s.removed[1000] != "tools/1002" {
		t.Fatal(got, s.queries, err)
	}
	s.invalid = true
	for _, set := range [][]string{keys, {"tools/../escape"}, {"private_keys/x"}, {"tools"}} {
		if _, err := job.Remove(ctx, set); !errors.Is(err, blob.ErrKey) || len(s.removed) != 2000 {
			t.Fatal("cleanup accepted invalid key", err)
		}
	}
}
