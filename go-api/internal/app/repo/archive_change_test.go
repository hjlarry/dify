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

func historyFixture(t *testing.T) (*repo.Store, usecase.Archiver, archive.CatalogEntry, archive.Batch, archive.Snapshot) {
	t.Helper()
	store, _ := logQueue(t)
	store.Pool = pgtest.Open(t)
	b := archiveHistory(t, store.Pool)
	ctx := t.Context()
	before, err := store.ArchiveSnapshot(ctx, b)
	if err != nil {
		t.Fatal(err)
	}
	a := usecase.Archiver{Store: store, Files: adapter.ArchiveFiles{Bundles: blob.Local{Root: t.TempDir()}}, Edition: "ENTERPRISE"}
	scan := usecase.ArchiveScan{Window: archive.Window{End: b.Runs[0].Created.Add(time.Hour), Shards: 1}, Batch: 10, Workers: 1}
	if _, err = a.Archive(ctx, scan); err != nil {
		t.Fatal(err)
	}
	rows, err := store.HistoryPage(ctx, archive.Page{Period: b.Period, Limit: 2})
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	return store, a, rows[0], b, before
}

func checkHistory(t *testing.T, s *repo.Store, b archive.Batch, expected archive.Snapshot) {
	t.Helper()
	data, err := s.ArchiveSnapshot(t.Context(), b)
	if err != nil {
		t.Fatal(err)
	}
	if err = expected.CheckLive(data, true); err != nil {
		t.Fatal(err)
	}
}

type failFinish struct{ archive.HistoryFiles }

func (failFinish) FinishChange(context.Context, archive.CatalogEntry, bool) error {
	return io.ErrUnexpectedEOF
}

func TestArchiveChange(t *testing.T) {
	s, a, row, b, original := historyFixture(t)
	ctx := t.Context()
	other := archiveHistory(t, s.Pool)
	before, err := s.ArchiveSnapshot(ctx, other)
	if err != nil {
		t.Fatal(err)
	}
	pgtest.Exec(t, s.Pool, `INSERT INTO go_workflow_jobs(run_id,tenant_id,app_id,task_id,payload,state)
 SELECT id,tenant_id,app_id,gen_random_uuid(),'opaque','finished' FROM workflow_runs`)
	check := func(restore, dry bool, want archive.Action) {
		t.Helper()
		got, err := a.ChangeBundle(ctx, row, restore, dry)
		if err != nil || got != want {
			t.Fatalf("restore %v dry %v got %v want %v: %v", restore, dry, got, want, err)
		}
	}
	check(true, false, archive.NoChange)
	check(false, true, archive.DeleteSource)
	checkHistory(t, s, b, original)
	if m, err := a.Files.HistoryMarks(ctx, row); err != nil || m != (archive.Marks{}) {
		t.Fatal(m, err)
	}
	for _, restore := range []bool{false, true} {
		if restore {
			check(true, true, archive.RestoreSource)
		}
		broken := a
		broken.Files = failFinish{a.Files}
		if _, err := broken.ChangeBundle(ctx, row, restore, false); !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatal(err)
		}
		if restore {
			checkHistory(t, s, b, original)
		} else {
			for _, table := range archive.TableNames() {
				var n int
				if err = s.Pool.QueryRow(ctx, "SELECT count(*) FROM "+table).Scan(&n); err != nil || n != 1 {
					t.Fatal(table, n, err)
				}
			}
		}
		if _, err := a.ChangeBundle(ctx, row, !restore, false); !errors.Is(err, archive.ErrTransition) {
			t.Fatal(err)
		}
		check(restore, false, archive.FinishMarkers)
		check(restore, false, archive.NoChange)
		checkHistory(t, s, other, before)
	}
	var id string
	if err = s.Pool.QueryRow(ctx, "SELECT run_id::text FROM go_workflow_jobs").Scan(&id); err != nil || id != other.Runs[0].ID {
		t.Fatal(id, err)
	}
	check(false, false, archive.DeleteSource)
	check(true, false, archive.RestoreSource)
	checkHistory(t, s, b, original)
}

func TestArchiveChangeBlockers(t *testing.T) {
	s, a, row, b, original := historyFixture(t)
	ctx := t.Context()
	db := s.Pool
	blocked := func(want error) {
		t.Helper()
		if _, err := a.ChangeBundle(ctx, row, false, false); !errors.Is(err, want) {
			t.Fatalf("got %v want %v", err, want)
		}
		if m, err := a.Files.HistoryMarks(ctx, row); err != nil || m != (archive.Marks{}) {
			t.Fatal(m, err)
		}
	}
	pgtest.Exec(t, db, `INSERT INTO go_workflow_jobs(run_id,tenant_id,app_id,task_id,payload,state)
 SELECT id,tenant_id,app_id,gen_random_uuid(),'opaque','running' FROM workflow_runs`)
	blocked(archive.ErrTransition)
	pgtest.Exec(t, db, "UPDATE go_workflow_jobs SET state='finished',effect_pending=true")
	blocked(archive.ErrTransition)
	pgtest.Exec(t, db, "UPDATE go_workflow_jobs SET effect_pending=false")
	pgtest.Exec(t, db, "INSERT INTO go_workflow_form_mail(recipient_id,run_id) SELECT gen_random_uuid(),run_id FROM go_workflow_jobs")
	blocked(archive.ErrTransition)
	pgtest.Exec(t, db, "DELETE FROM go_workflow_form_mail")
	pgtest.Exec(t, db, "UPDATE go_workflow_jobs SET app_id=gen_random_uuid()")
	blocked(archive.ErrTransition)
	pgtest.Exec(t, db, "DELETE FROM go_workflow_jobs")
	pgtest.Exec(t, db, "INSERT INTO go_app_deletions(tenant_id,app_id) SELECT tenant_id,app_id FROM workflow_node_executions")
	blocked(archive.ErrTransition)
	pgtest.Exec(t, db, "DELETE FROM go_app_deletions")
	pgtest.Exec(t, db, "UPDATE workflow_pause_reasons SET message='changed'")
	blocked(archive.ErrDrift)
	pgtest.Exec(t, db, "UPDATE workflow_pause_reasons SET message='Message'")
	checkHistory(t, s, b, original)
	pgtest.Exec(t, db, "UPDATE workflow_run_archive_bundles SET row_count=row_count+1")
	blocked(archive.ErrDrift)
	pgtest.Exec(t, db, "UPDATE workflow_run_archive_bundles SET row_count=row_count-1")
	if _, err := s.RequestArchiveDeletion(ctx, b.WorkspaceMonth); err != nil {
		t.Fatal(err)
	}
	blocked(archive.ErrDrift)
	checkHistory(t, s, b, original)
}

func TestArchiveChangeRollback(t *testing.T) {
	s, a, row, b, before := historyFixture(t)
	ctx := t.Context()
	pgtest.Exec(t, s.Pool, `CREATE FUNCTION fail_history_change() RETURNS trigger AS $$
 BEGIN RAISE EXCEPTION 'interrupted';END; $$ LANGUAGE plpgsql`)
	for _, restore := range []bool{false, true} {
		table, verb := "workflow_runs", "DELETE"
		if restore {
			table, verb = "workflow_trigger_logs", "INSERT"
		}
		pgtest.Exec(t, s.Pool, "CREATE TRIGGER interrupt BEFORE "+verb+" ON "+table+" FOR EACH ROW EXECUTE FUNCTION fail_history_change()")
		if _, err := a.ChangeBundle(ctx, row, restore, false); err == nil {
			t.Fatal("expected final table write failure")
		}
		marks, err := a.Files.HistoryMarks(ctx, row)
		if err != nil || marks.Restoring != restore || marks.Deleting == restore {
			t.Fatal(marks, err)
		}
		if !restore {
			checkHistory(t, s, b, before)
		} else {
			for _, name := range archive.TableNames() {
				var n int
				if err = s.Pool.QueryRow(ctx, "SELECT count(*) FROM "+name).Scan(&n); err != nil || n != 0 {
					t.Fatal(name, n, err)
				}
			}
		}
		pgtest.Exec(t, s.Pool, "DROP TRIGGER interrupt ON "+table)
		if _, err := a.ChangeBundle(ctx, row, restore, false); err != nil {
			t.Fatal(err)
		}
	}
	checkHistory(t, s, b, before)
}

func TestArchiveChangePartial(t *testing.T) {
	s, a, row, b, before := historyFixture(t)
	ctx := t.Context()
	pgtest.Exec(t, s.Pool, "DELETE FROM workflow_node_executions")
	if _, err := a.ChangeBundle(ctx, row, true, false); !errors.Is(err, archive.ErrDrift) {
		t.Fatal(err)
	}
	if _, err := a.ChangeBundle(ctx, row, false, false); err != nil {
		t.Fatal(err)
	}
	if _, err := a.ChangeBundle(ctx, row, true, false); err != nil {
		t.Fatal(err)
	}
	checkHistory(t, s, b, before)
}

func TestArchiveChangePages(t *testing.T) {
	s, a, _, b, _ := historyFixture(t)
	ctx := t.Context()
	archiveHistory(t, s.Pool)
	if _, err := a.Archive(ctx, usecase.ArchiveScan{Window: archive.Window{End: b.Runs[0].Created.Add(time.Hour), Shards: 1}, Batch: 4, Workers: 1}); err != nil {
		t.Fatal(err)
	}
	p := archive.Page{Period: b.Period, Limit: 3}
	rows, err := s.HistoryPage(ctx, p)
	if err != nil || len(rows) != 2 {
		t.Fatal(rows, err)
	}
	p.Shard = "01-of-02"
	if _, err := a.Maintain(ctx, usecase.HistoryOptions{Page: p, Shards: 2}); !errors.Is(err, archive.ErrScope) {
		t.Fatal(err)
	}
	p.Shard = "00-of-01"
	pgtest.Exec(t, s.Pool, "UPDATE workflow_runs SET status='stopped' WHERE tenant_id=$1", rows[1].Tenant)
	o := usecase.HistoryOptions{Page: p, Shards: 1, All: true, Dry: true}
	for _, dry := range []bool{true, false} {
		o.Dry = dry
		r, err := a.Maintain(ctx, o)
		if !errors.Is(err, archive.ErrDrift) || r.Failed != rows[1].CatalogID || r.Bundles != 1 {
			t.Fatal(r, err)
		}
		if dry && (r.After != "" || r.PreviewAfter != rows[0].CatalogID) || !dry && (r.PreviewAfter != "" || r.After != rows[0].CatalogID) {
			t.Fatal(r)
		}
	}
	pgtest.Exec(t, s.Pool, "UPDATE workflow_runs SET status='succeeded' WHERE tenant_id=$1", rows[1].Tenant)
	o.Page.After = rows[0].CatalogID
	if r, err := a.Maintain(ctx, o); err != nil || r.Runs != 1 || r.After != rows[1].CatalogID {
		t.Fatal(r, err)
	}
}
