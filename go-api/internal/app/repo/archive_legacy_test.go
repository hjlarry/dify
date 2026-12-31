package repo_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain/archive"
	"github.com/langgenius/dify/go-api/internal/app/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

type legacySource struct {
	archive.HistoryFiles
	snapshot archive.Snapshot
}

func (f legacySource) ReadLegacyHistory(ctx context.Context, r archive.LegacyRun) (archive.Snapshot, error) {
	return f.snapshot, r.Check(f.snapshot)
}

func TestArchiveLegacyTransaction(t *testing.T) {
	s, _ := logQueue(t)
	db := pgtest.Open(t)
	s.Pool = db
	b := archiveHistory(t, db)
	ctx := t.Context()
	id := b.IDs()[0]
	pgtest.Exec(t, db, `INSERT INTO workflow_app_logs(tenant_id,app_id,workflow_id,workflow_run_id,created_from,created_by_role,created_by)
 SELECT tenant_id,app_id,workflow_id,workflow_run_id,created_from,created_by_role,created_by FROM workflow_app_logs`)
	pgtest.Exec(t, db, `INSERT INTO workflow_archive_logs(log_id,tenant_id,app_id,workflow_id,workflow_run_id,created_by_role,created_by,run_version,run_status,run_triggered_from,run_created_at)
 SELECT l.id,r.tenant_id,r.app_id,r.workflow_id,r.id,r.created_by_role,r.created_by,r.version,r.status,r.triggered_from,r.created_at FROM workflow_runs r JOIN workflow_app_logs l ON l.workflow_run_id=r.id`)
	r, err := s.LegacyHistory(ctx, id)
	if err != nil || len(r.Logs) != 2 {
		t.Fatal(r, err)
	}
	origin, err := s.ArchiveSnapshot(ctx, b)
	if err != nil {
		t.Fatal(err)
	}
	a := usecase.Archiver{Store: s, Files: legacySource{snapshot: origin}}
	if _, err = a.ChangeLegacy(ctx, id, []string{uuid.NewString()}, false, false); !errors.Is(err, archive.ErrScope) {
		t.Fatal(err)
	}
	check := func(restore, dry bool, n int64) {
		t.Helper()
		got, err := a.ChangeLegacy(ctx, id, []string{b.Tenant}, restore, dry)
		if err != nil || got != n {
			t.Fatal(got, n, err)
		}
	}
	check(false, true, 8)
	check(true, true, 0)
	checkHistory(t, s, b, origin)
	pgtest.Exec(t, db, "UPDATE workflow_archive_logs SET app_id=gen_random_uuid() WHERE id=$1", r.Logs[0])
	if _, err = s.LegacyHistory(ctx, id); !errors.Is(err, archive.ErrDrift) {
		t.Fatal(err)
	}
	pgtest.Exec(t, db, "UPDATE workflow_archive_logs SET app_id=$1 WHERE id=$2", r.App, r.Logs[0])
	calls := 0
	if _, err = s.ChangeLegacyHistory(ctx, r, origin, false, false, func() bool { calls++; return calls == 1 }); !errors.Is(err, archive.ErrTransition) {
		t.Fatal(err)
	}
	checkHistory(t, s, b, origin)
	check(false, false, 8)
	check(true, true, 8)
	calls = 0
	if _, err = s.ChangeLegacyHistory(ctx, r, origin, true, false, func() bool { calls++; return calls == 1 }); !errors.Is(err, archive.ErrTransition) {
		t.Fatal(err)
	}
	check(true, true, 8)
	pgtest.Exec(t, db, `INSERT INTO workflow_pause_reasons(id,pause_id,type_,form_id,node_id,message) VALUES($1,$2,'human-input','form','node','Changed')`, origin["workflow_pause_reasons"][0].String("id"), origin["workflow_pauses"][0].String("id"))
	if _, err = a.ChangeLegacy(ctx, id, nil, true, false); !errors.Is(err, archive.ErrDrift) {
		t.Fatal(err)
	}
	reason := origin["workflow_pause_reasons"][0]
	pgtest.Exec(t, db, "UPDATE workflow_pause_reasons SET message=$1,created_at=$2,updated_at=$3", reason["message"], reason["created_at"], reason["updated_at"])
	check(true, true, 7)
	check(true, false, 7)
	checkHistory(t, s, b, origin)
	if _, err = s.LegacyHistory(ctx, id); !errors.Is(err, archive.ErrScope) {
		t.Fatal(err)
	}
}
