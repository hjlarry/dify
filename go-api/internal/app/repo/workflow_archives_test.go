package repo_test

import (
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain/archive"
	"github.com/langgenius/dify/go-api/internal/app/repo"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestWorkflowArchiveDeletion(t *testing.T) {
	db := pgtest.Open(t)
	store := &repo.Store{Pool: db}
	ctx := t.Context()
	m := archive.WorkspaceMonth{Tenant: uuid.NewString(), Period: archive.Period{Year: 2026, Month: 4}}
	other := m
	other.Tenant = uuid.NewString()
	add := func(w archive.WorkspaceMonth, shard string) {
		pgtest.Exec(t, db, `INSERT INTO workflow_run_archive_bundles (tenant_id,year,month,shard,bundle_id,workflow_run_count,row_count,archive_bytes,archived_at)
 VALUES ($1,$2,$3,$4,'bundle',2,5,6000000000,now())`, w.Tenant, w.Year, w.Month, shard)
	}
	request := func(want string) {
		t.Helper()
		if got, err := store.RequestArchiveDeletion(ctx, m); err != nil || got != want {
			t.Fatal(err, got, want)
		}
	}
	check := func(w archive.WorkspaceMonth, status ...string) {
		t.Helper()
		rows, err := store.ArchiveIndex(ctx, w.Tenant, w.Period)
		if err != nil || len(rows) != len(status) {
			t.Fatal(err, len(rows))
		}
		for i, r := range rows {
			if r.Deletion != status[i] || r.Bytes != 6000000000 || r.Period != w.Period {
				t.Fatal(r.CatalogID, r.Deletion)
			}
		}
	}
	claim := func() []archive.Bundle {
		rows, err := store.ClaimArchiveDeletion(ctx, m)
		if err != nil || len(rows) != 2 {
			t.Fatal(err, len(rows))
		}
		return rows
	}
	request(archive.Completed)
	add(m, "b")
	add(m, "a")
	add(other, "a")
	request(archive.Pending)
	rows := claim()
	request(archive.Processing)
	if pending, err := store.PendingArchiveDeletions(ctx); err != nil || len(pending) != 1 || pending[0] != m {
		t.Fatal(err, pending)
	}
	if err := store.FinishArchiveDeletion(ctx, m, rows, false); err != nil {
		t.Fatal(err)
	}
	check(m, archive.Failed, archive.Failed)
	if pending, err := store.PendingArchiveDeletions(ctx); err != nil || len(pending) != 0 {
		t.Fatal(err, pending)
	}
	request(archive.Pending)
	claim()
	rows = claim()
	add(m, "c")
	invalid := append(rows, archive.Bundle{CatalogID: uuid.NewString()})
	if err := store.FinishArchiveDeletion(ctx, m, invalid, true); err == nil {
		t.Fatal("partial deletion committed")
	}
	check(m, archive.Processing, archive.Processing, "")
	if err := store.FinishArchiveDeletion(ctx, m, rows, true); err != nil {
		t.Fatal(err)
	}
	check(m, "")
	check(other, "")
}
