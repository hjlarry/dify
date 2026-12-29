package repo_test

import (
	"context"
	"errors"
	"io/fs"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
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

func TestDeletionStorageRetry(t *testing.T) {
	store, sc := fixture(t)
	ctx := t.Context()
	exec := func(q string, args ...any) { t.Helper(); pgtest.Exec(t, store.Pool, q, args...) }
	sc.App = uuid.NewString()
	other := uuid.NewString()
	exec(`INSERT INTO go_app_deletions(tenant_id,app_id) VALUES($1,$2)`, sc.Tenant, sc.App)
	files := blob.Local{Root: t.TempDir()}
	for _, key := range []string{"tool", "pause", "shared", "draft", "owned", "other"} {
		if err := files.Create(ctx, "objects/"+key, []byte(key)); err != nil {
			t.Fatal(err)
		}
	}
	run, pause, end := uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec(`INSERT INTO workflow_runs(id,tenant_id,app_id,workflow_id,type,triggered_from,version,status,created_by_role,created_by)
	 VALUES($1,$2,$3,gen_random_uuid(),'workflow','app-run','v','stopped','account',$4)`, run, sc.Tenant, sc.App, sc.Account)
	exec(`INSERT INTO workflow_pauses(id,workflow_id,workflow_run_id,state_object_key) VALUES($1,gen_random_uuid(),$2,'objects/pause')`, pause, run)
	exec(`INSERT INTO workflow_pause_reasons(id,pause_id,type_,form_id,node_id,message) VALUES(gen_random_uuid(),$1,'human','form','node','wait')`, pause)
	exec(`INSERT INTO end_users(id,tenant_id,app_id,type,session_id) VALUES($1,$2,$3,'api','owner')`, end, sc.Tenant, sc.App)
	exec(`INSERT INTO tool_files(tenant_id,user_id,file_key,mimetype,name,size) VALUES($1,$2,'objects/tool','text/plain','file.txt',10)`, sc.Tenant, end)
	for _, key := range []string{"shared", "draft", "owned", "other"} {
		id := uuid.NewString()
		exec(`INSERT INTO upload_files(id,tenant_id,storage_type,key,name,size,extension,created_by) VALUES($1,$2,'local',$3,'data',10,'txt',$4)`, id, sc.Tenant, "objects/"+key, sc.Account)
		if key == "draft" {
			exec(`INSERT INTO workflow_draft_variable_files(tenant_id,app_id,user_id,upload_file_id,size,value_type) VALUES($1,$2,$3,$4,10,'string')`, sc.Tenant, sc.App, sc.Account, id)
			continue
		}
		add := func(app string) {
			exec(`INSERT INTO workflow_node_execution_offload(tenant_id,app_id,type,file_id) VALUES($1,$2,'outputs',$3)`, sc.Tenant, app, id)
		}
		if key != "other" {
			add(sc.App)
		}
		if key != "owned" {
			add(other)
		}
	}
	job, err := store.ClaimDeletion(ctx)
	if err != nil || job.Lease == "" {
		t.Fatal(err)
	}
	offline := errors.New("storage unavailable")
	n, err := store.CleanDeletionFiles(ctx, job, func(ctx context.Context, key string) error {
		if key == "objects/draft" {
			return offline
		}
		return files.Remove(ctx, key)
	})
	if n != 4 || !errors.Is(err, offline) {
		t.Fatal(n, err)
	}
	check := func(q string, n int) {
		t.Helper()
		var got int
		if err := store.Pool.QueryRow(ctx, q).Scan(&got); err != nil || got != n {
			t.Fatal(q, got, n, err)
		}
	}
	check("SELECT count(*) FROM workflow_pause_reasons", 0)
	check("SELECT count(*) FROM workflow_pauses", 0)
	check("SELECT count(*) FROM tool_files", 0)
	check("SELECT count(*) FROM workflow_draft_variable_files", 1)
	check("SELECT count(*) FROM upload_files", 3)
	check("SELECT count(*) FROM workflow_node_execution_offload", 2)
	_, err = store.CleanDeletionFiles(ctx, job, func(ctx context.Context, key string) error {
		exec("UPDATE go_app_deletions SET available_at=now()")
		return files.Remove(ctx, key)
	})
	if !errors.Is(err, domain.ErrDeletionExpired) {
		t.Fatal("stale writer", err)
	}
	check("SELECT count(*) FROM workflow_draft_variable_files", 1)
	job, err = store.ClaimDeletion(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n, err = store.CleanDeletionFiles(ctx, job, files.Remove); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	check("SELECT count(*) FROM workflow_draft_variable_files", 0)
	check("SELECT count(*) FROM upload_files", 2)
	for _, key := range []string{"tool", "pause", "shared", "draft", "owned", "other"} {
		_, err := files.Read(ctx, "objects/"+key, 256)
		if key == "shared" || key == "other" {
			if err != nil {
				t.Fatal(key, err)
			}
		} else if !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(key, err)
		}
	}
}
