package repo_test

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/app/adapter"
	"github.com/langgenius/dify/go-api/internal/app/domain/archive"
	"github.com/langgenius/dify/go-api/internal/app/repo"
	"github.com/langgenius/dify/go-api/internal/app/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

type interruptedCatalog struct{ *repo.Store }

func (s interruptedCatalog) RegisterArchive(context.Context, archive.Stored) error {
	return io.ErrUnexpectedEOF
}

type archivePlans map[string]string

func (p archivePlans) Plans(_ context.Context, ids []string) (map[string]string, error) {
	rows := map[string]string{}
	for _, id := range ids {
		rows[id] = p[id]
	}
	return rows, nil
}

func TestArchiveProducerRestart(t *testing.T) {
	ctx := t.Context()
	store, _ := logQueue(t)
	store.Pool = pgtest.Open(t)
	b := archiveHistory(t, store.Pool)
	files := adapter.ArchiveFiles{Bundles: blob.Local{Root: t.TempDir()}}
	archiver := usecase.Archiver{Store: interruptedCatalog{store}, Files: files, Edition: "ENTERPRISE"}
	scan := usecase.ArchiveScan{Window: archive.Window{End: b.Runs[0].Created.Add(time.Hour), Shards: 1}, Batch: 1, Workers: 2}
	if _, err := archiver.Archive(ctx, scan); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatal(err)
	}
	if rows, err := store.ArchiveIndex(ctx, b.Tenant, b.Period); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
	inv, err := files.Inventory(ctx, b.WorkspaceMonth)
	if err != nil || len(inv.Entries) != 1 {
		t.Fatal(inv, err)
	}
	// A second run arrives in the original source window. Recovery must
	// repair the catalog before publishing just the new row.
	pgtest.Exec(t, store.Pool, `INSERT INTO workflow_runs(tenant_id,app_id,workflow_id,type,triggered_from,version,status,created_by_role,created_by,created_at)
 SELECT tenant_id,app_id,workflow_id,type,triggered_from,version,status,created_by_role,created_by,created_at FROM workflow_runs WHERE id=$1`, b.Runs[0].ID)
	archiver.Store = store
	scan.Batch = 4
	r, err := archiver.Archive(ctx, scan)
	if err != nil || r.Runs != 1 || r.Existing != 1 || r.Reconciled != 1 || r.Rows != 1 {
		t.Fatal(r, err)
	}
	rows, err := store.ArchiveIndex(ctx, b.Tenant, b.Period)
	if err != nil || len(rows) != 2 || rows[0].Rows+rows[1].Rows != 8 {
		t.Fatal(rows, err)
	}
	// Change shard count. Both prior manifests are still authoritative.
	for scan.Window.Shards = 2; scan.Window.Shard < 2; scan.Window.Shard++ {
		r, err = archiver.Archive(ctx, scan)
		if err != nil || r.Existing != r.Scanned || r.Runs != 0 || r.Reconciled != 0 {
			t.Fatal(r, err)
		}
	}
	if _, err = store.RequestArchiveDeletion(ctx, b.WorkspaceMonth); err != nil {
		t.Fatal(err)
	}
	scan.Window.Shards, scan.Window.Shard = 1, 0
	if _, err = archiver.Archive(ctx, scan); err == nil {
		t.Fatal("published over pending deletion")
	}
}

func TestArchivePaidPlans(t *testing.T) {
	ctx := t.Context()
	store, _ := logQueue(t)
	store.Pool = pgtest.Open(t)
	team, pro, free := archiveHistory(t, store.Pool), archiveHistory(t, store.Pool), archiveHistory(t, store.Pool)
	files := adapter.ArchiveFiles{Bundles: blob.Local{Root: t.TempDir()}}
	plans := archivePlans{team.Tenant: "team", pro.Tenant: "professional"}
	a := usecase.Archiver{Store: store, Files: files, Edition: "CLOUD", Billing: plans}
	scan := usecase.ArchiveScan{Window: archive.Window{End: team.Runs[0].Created.Add(time.Hour), Shards: 1}, Batch: 3, Workers: 3}
	if _, err := a.Archive(ctx, scan); err == nil {
		t.Fatal("missing plan")
	}
	plans[free.Tenant] = "sandbox"
	plan, err := a.Plan(ctx, scan.Window)
	if err != nil {
		t.Fatal(err)
	}
	var totals usecase.ArchivePrefix
	for _, row := range plan {
		totals.Paid += row.Paid
		totals.Unpaid += row.Unpaid
		totals.Runs += row.Runs
		totals.Nodes += row.Nodes
	}
	if totals.Paid != 2 || totals.Unpaid != 1 || totals.Runs != 3 || totals.Nodes != 3 {
		t.Fatal(plan)
	}
	scan.Dry = true
	preview, err := a.Archive(ctx, scan)
	if err != nil || preview.Unpaid != 1 || preview.Runs != 2 || preview.Rows != 14 || preview.Bytes == 0 {
		t.Fatal(preview, err)
	}
	if keys, err := files.Bundles.ListTree(ctx, "workflow-runs"); err != nil || len(keys) != 0 {
		t.Fatal(keys, err)
	}
	scan.Dry = false
	saved, err := a.Archive(ctx, scan)
	if err != nil || saved.Unpaid != 1 || saved.Runs != 2 || saved.Rows != 14 {
		t.Fatal(saved, err)
	}
	inv, err := files.Inventory(ctx, free.WorkspaceMonth)
	if err != nil || len(inv.Entries) != 0 {
		t.Fatal(inv, err)
	}
	a.Edition = "COMMUNITY"
	a.Billing = nil
	scan.Tenants = []string{free.Tenant}
	saved, err = a.Archive(ctx, scan)
	if err != nil || saved.Scanned != 1 || saved.Runs != 1 || saved.Unpaid != 0 {
		t.Fatal(saved, err)
	}
}
