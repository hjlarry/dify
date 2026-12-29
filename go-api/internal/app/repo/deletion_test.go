package repo_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestAppDeletionQueue(t *testing.T) {
	s, sc := fixture(t)
	ctx := t.Context()
	exec := func(q string, args ...any) { t.Helper(); pgtest.Exec(t, s.Pool, q, args...) }
	sc.App = uuid.NewString()
	exec(`INSERT INTO apps(id,tenant_id,name,mode,enable_api,enable_site) VALUES($1,$2,'remove','workflow',true,true)`, sc.App, sc.Tenant)
	run := uuid.NewString()
	exec(`INSERT INTO workflow_runs(id,tenant_id,app_id,workflow_id,type,triggered_from,version,status,created_by_role,created_by)
	 VALUES($1,$2,$3,gen_random_uuid(),'workflow','app-run','v','paused','account',$4)`, run, sc.Tenant, sc.App, sc.Account)
	exec(`INSERT INTO go_workflow_jobs(run_id,tenant_id,app_id,task_id,payload,state) VALUES($1,$2,$3,gen_random_uuid(),'','paused')`, run, sc.Tenant, sc.App)
	exec(`INSERT INTO go_message_tasks(task_id,tenant_id,app_id,message_id,expires_at)
	 VALUES(gen_random_uuid(),$1,$2,gen_random_uuid(),now()+interval '30 seconds')`, sc.Tenant, sc.App)
	if err := s.Remove(ctx, sc); err != nil {
		t.Fatal(err)
	}
	var stopped bool
	err := s.Pool.QueryRow(ctx, `SELECT r.stop_requested_at IS NOT NULL AND r.status='scheduled' AND r.agent_calls_closed_at IS NOT NULL
	 AND j.state='ready' AND m.stopping FROM workflow_runs r JOIN go_workflow_jobs j ON j.run_id=r.id JOIN go_message_tasks m ON m.app_id=r.app_id
	 WHERE r.id=$1`, run).Scan(&stopped)
	if err != nil || !stopped {
		t.Fatal("deletion did not request cancellation", err)
	}
	take := func(want bool) domain.Deletion {
		t.Helper()
		job, err := s.ClaimDeletion(ctx)
		if err != nil || (job.Lease != "") != want {
			t.Fatal("wrong lease", job, err)
		}
		if want && (job.Tenant != sc.Tenant || job.App != sc.App) {
			t.Fatal(job)
		}
		return job
	}
	take(false)
	exec("UPDATE go_workflow_jobs SET state='finished' WHERE run_id=$1", run)
	take(false)
	exec("UPDATE go_message_tasks SET expires_at=now() WHERE app_id=$1", sc.App)
	first := take(true)
	take(false)
	exec("UPDATE go_app_deletions SET available_at=now() WHERE app_id=$1", sc.App)
	second := take(true)
	if first.Lease == second.Lease || first.Attempt != 1 || second.Attempt != 2 {
		t.Fatal("stale lease was not replaced")
	}
	if err := s.ReleaseDeletion(ctx, first, 0); !errors.Is(err, domain.ErrDeletionExpired) {
		t.Fatal(err)
	}
	second.UploadsAfter = uuid.NewString()
	if err := s.ReleaseDeletion(ctx, second, 0); err != nil {
		t.Fatal(err)
	}
	third := take(true)
	if third.UploadsAfter != second.UploadsAfter || third.Attempt != 1 {
		t.Fatal("lost progress")
	}
	if err := s.ReleaseDeletion(ctx, third, 60); err != nil {
		t.Fatal(err)
	}
	take(false)
	// Never execute an old cleanup against a recreated app, even if tenant
	// metadata on the deletion was wrong.
	exec("UPDATE go_app_deletions SET available_at=now()")
	exec(`INSERT INTO apps(id,tenant_id,name,mode,enable_api,enable_site) VALUES($1,gen_random_uuid(),'reused','workflow',true,true)`, sc.App)
	take(false)
}
