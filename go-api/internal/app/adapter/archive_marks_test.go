package adapter

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/app/domain/archive"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
)

type stuckMarker struct {
	blob.Store
	name string
}

func (s stuckMarker) Remove(ctx context.Context, key string) error {
	if strings.HasSuffix(key, s.name) {
		return io.ErrUnexpectedEOF
	}
	return s.Store.Remove(ctx, key)
}

func TestArchiveMarkerRecovery(t *testing.T) {
	ctx := t.Context()
	w, b, data := publishFixture(t)
	a := ArchiveFiles{Bundles: blob.Local{Root: t.TempDir()}}
	current, err := a.PublishHistory(ctx, w, b, data, false)
	if err != nil {
		t.Fatal(err)
	}
	row := archive.CatalogEntry{Tenant: b.Tenant, Bundle: current.Bundle}
	for _, key := range []string{restoredSource, deletingSource, deletedSource, restoringSource} {
		for _, restore := range []bool{false, true} {
			if err := a.StartChange(ctx, row, restore); err != nil {
				t.Fatal(err)
			}
			if restore == (key == deletedSource || key == restoringSource) {
				fail := ArchiveFiles{Bundles: stuckMarker{a.Bundles, key}}
				if err := fail.FinishChange(ctx, row, restore); !errors.Is(err, io.ErrUnexpectedEOF) {
					t.Fatal(err)
				}
				marks, err := a.HistoryMarks(ctx, row)
				if err != nil {
					t.Fatal(err)
				}
				live := archive.Snapshot{}
				for _, name := range archive.TableNames() {
					live[name] = nil
				}
				if restore {
					live = data
				}
				action, err := marks.Decide(restore, data, live)
				if err != nil || action != archive.FinishMarkers {
					t.Fatal(key, marks, action, err)
				}
			}
			if err := a.FinishChange(ctx, row, restore); err != nil {
				t.Fatal(err)
			}
			if err := a.FinishChange(ctx, row, restore); err != nil {
				t.Fatal(err)
			}
			marks, err := a.HistoryMarks(ctx, row)
			if err != nil || marks != (archive.Marks{Restored: restore, Deleted: !restore}) {
				t.Fatal(marks, err)
			}
		}
	}
}
