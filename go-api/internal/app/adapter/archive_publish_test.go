package adapter

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain/archive"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
)

func publishFixture(t *testing.T) (archive.Window, archive.Batch, archive.Snapshot) {
	t.Helper()
	created := time.Date(2025, 2, 17, 12, 7, 15, 3000, time.UTC)
	run := archive.Run{ID: uuid.NewString(), Tenant: uuid.NewString(), Created: created}
	w := archive.Window{Start: created.Add(-time.Hour), End: created.Add(time.Hour), Shards: 1}
	groups, err := w.Batches([]archive.Run{run})
	if err != nil {
		t.Fatal(err)
	}
	data := archive.Snapshot{}
	for _, name := range archive.TableNames() {
		data[name] = nil
	}
	row := archive.Record{}
	for _, col := range archive.Columns("workflow_runs") {
		row[col] = nil
	}
	row["tenant_id"], row["id"], row["created_at"] = run.Tenant, run.ID, created
	row["app_id"], row["workflow_id"] = uuid.NewString(), uuid.NewString()
	row["type"], row["status"], row["triggered_from"], row["version"] = "workflow", "succeeded", "debugging", "draft"
	row["created_by_role"], row["created_by"] = "account", uuid.NewString()
	row["total_tokens"], row["elapsed_time"] = int64(270), 0.018
	data["workflow_runs"] = []archive.Record{row}
	return w, groups[0], data
}

type interruptedArchive struct {
	blob.Store
	calls int
}

func (s *interruptedArchive) CreateFrom(ctx context.Context, key string, file io.ReadSeeker) error {
	s.calls++
	if s.calls == 4 {
		return io.ErrUnexpectedEOF
	}
	return s.Store.CreateFrom(ctx, key, file)
}

func TestArchivePublishRecovery(t *testing.T) {
	w, b, data := publishFixture(t)
	store := &interruptedArchive{Store: blob.Local{Root: t.TempDir()}}
	a := ArchiveFiles{Bundles: store}
	ctx := t.Context()
	estimate, err := a.PublishHistory(ctx, w, b, data, true)
	if err != nil || estimate.Rows != 1 || estimate.Bytes <= 0 || store.calls != 0 {
		t.Fatal(estimate, err)
	}
	prefix, _ := bundlePrefix(b.WorkspaceMonth, estimate.Bundle)
	if _, err := a.PublishHistory(ctx, w, b, data, false); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatal(err)
	}
	if _, err := store.Size(ctx, prefix+"/manifest.json"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("published incomplete bundle", err)
	}
	if keys, err := store.ListTree(ctx, prefix); err != nil || len(keys) != 3 {
		t.Fatal(keys, err)
	}
	stored, err := a.PublishHistory(ctx, w, b, data, false)
	if err != nil {
		t.Fatal(err)
	}
	retry, err := a.PublishHistory(ctx, w, b, data, false)
	if err != nil || !reflect.DeepEqual(stored, retry) || store.calls != 11 {
		t.Fatal(retry, err, store.calls)
	}
	data["workflow_runs"][0]["outputs"] = "changed"
	if _, err := a.PublishHistory(ctx, w, b, data, false); !errors.Is(err, archive.ErrDrift) {
		t.Fatal(err)
	}
	if err := store.Replace(ctx, prefix+"/workflow_runs.parquet", []byte("corrupt")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.ReadHistory(ctx, b.WorkspaceMonth, stored.Bundle); !errors.Is(err, errArchiveData) {
		t.Fatal(err)
	}
	if _, err := a.PublishHistory(ctx, w, b, data, false); !errors.Is(err, errArchiveData) {
		t.Fatal("overwrote an existing archive", err)
	}
}
