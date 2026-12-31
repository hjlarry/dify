package repo_test

import (
	"errors"
	"github.com/langgenius/dify/go-api/internal/app/adapter"
	"github.com/langgenius/dify/go-api/internal/app/domain/archive"
	"github.com/langgenius/dify/go-api/internal/app/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"testing"
	"time"
)

func TestArchiveBackfill(t *testing.T) {
	s, a, _, b, _ := historyFixture(t)
	ctx := t.Context()
	db := s.Pool
	other := archiveHistory(t, db)
	if _, err := a.Archive(ctx, usecase.ArchiveScan{Window: archive.Window{End: b.Runs[0].Created.Add(time.Hour), Shards: 1}, Batch: 4, Workers: 1}); err != nil {
		t.Fatal(err)
	}
	pgtest.Exec(t, db, "DELETE FROM workflow_run_archive_bundles")
	for _, f := range []archive.Backfill{{Year: 2023}, {Year: 2024, Month: 1}, {Tenants: []string{"00000000-0000-0000-0000-000000000000"}}} {
		if r, err := a.Backfill(ctx, f); err != nil || r.Found != 0 {
			t.Fatal(f, r, err)
		}
	}
	if r, err := a.Backfill(ctx, archive.Backfill{Tenants: []string{other.Tenant}}); err != nil || r.Found != 1 || r.Upserted != 1 || r.Rows != 7 {
		t.Fatal(r, err)
	}
	if _, err := s.RequestArchiveDeletion(ctx, other.WorkspaceMonth); err != nil {
		t.Fatal(err)
	}
	if r, err := a.Backfill(ctx, archive.Backfill{}); !errors.Is(err, archive.ErrDrift) || r.Failed != 1 || r.Upserted != 1 {
		t.Fatal(r, err)
	}
	entries, err := a.Files.FindHistory(ctx, archive.Backfill{Tenants: []string{b.Tenant}})
	if err != nil || len(entries) != 1 {
		t.Fatal(entries, err)
	}
	row := entries[0]
	prefix := "workflow-runs/v2/tenant_prefix=" + b.Tenant[:1] + "/tenant_id=" + b.Tenant + "/year=2024/month=08/shard=" + row.Shard + "/bundle=" + row.Ref.Bundle
	storage := a.Files.(adapter.ArchiveFiles).Bundles
	if err = storage.Replace(ctx, prefix+"/manifest.json", []byte("{}")); err != nil {
		t.Fatal(err)
	}
	if r, err := a.Backfill(ctx, archive.Backfill{Dry: true}); err == nil || r.Failed != 1 || r.Processed != 1 || r.Upserted != 0 {
		t.Fatal(r, err)
	}
}
