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
	if err := s.ReleaseDeletion(ctx, second, 0); err != nil {
		t.Fatal(err)
	}
	third := take(true)
	if third.Attempt != 1 {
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

func TestDeletedApplicationData(t *testing.T) {
	s, sc := fixture(t)
	ctx := t.Context()
	sc.App = uuid.NewString()
	other, connection := uuid.NewString(), uuid.NewString()
	exec := func(q string, args ...any) { t.Helper(); pgtest.Exec(t, s.Pool, q, args...) }
	exec(`INSERT INTO end_user_connections(id,tenant_id,account_id,provider,credential_type,name,encrypted_credentials,status)
	 VALUES($1,$2,$3,'p','api-key','saved','encrypted','connected')`, connection, sc.Tenant, sc.Account)
	for _, app := range []string{sc.App, other} {
		c := uuid.NewString()
		exec(`INSERT INTO apps(id,tenant_id,name,mode,enable_api,enable_site) VALUES($1,$2,'cleanup','chat',true,true)`, app, sc.Tenant)
		exec(`INSERT INTO tool_published_apps(app_id,user_id,description,llm_description,query_description,query_name,tool_name,author)
		 VALUES($1,$2,'','','','q',$3,'author')`, app, sc.Account, app)
		exec(`INSERT INTO conversations(id,app_id,mode,name,inputs,status,from_source) VALUES($1,$2,'chat','C','{}','normal','api')`, c, app)
		count := 501
		if app == other {
			count = 1
		}
		exec(`WITH batch AS (INSERT INTO messages(app_id,conversation_id,inputs,query,message,message_unit_price,answer,answer_unit_price,currency,from_source)
		 SELECT $1,$2,'{}','Q','{}',0,'A',0,'USD','api' FROM generate_series(1,$3::int) RETURNING id)
		 INSERT INTO message_chains(message_id,type) SELECT id,'chain' FROM batch`, app, c, count)
		exec(`INSERT INTO app_connections(id,tenant_id,app_id,workflow_id,node_id,end_user_id,provider,connection_id)
		 VALUES(gen_random_uuid(),$1,$2,gen_random_uuid(),'node',gen_random_uuid(),'p',$3)`, sc.Tenant, app, connection)
		exec(`INSERT INTO session_connections(id,tenant_id,app_id,workflow_id,node_id,session_id,provider,connection_id)
		 VALUES(gen_random_uuid(),$1,$2,gen_random_uuid(),'node',gen_random_uuid(),'p',$3)`, sc.Tenant, app, connection)
		exec("INSERT INTO trace_app_config(app_id) VALUES($1)", app)
		exec(`INSERT INTO end_users(tenant_id,app_id,type,session_id) VALUES($1,$2,'api','keep-until-storage')`, sc.Tenant, app)
	}
	if err := s.Remove(ctx, sc); err != nil {
		t.Fatal(err)
	}
	job, err := s.ClaimDeletion(ctx)
	if err != nil || job.App != sc.App {
		t.Fatal(job, err)
	}
	check := func(q string, n int) {
		t.Helper()
		var got int
		if err := s.Pool.QueryRow(ctx, q).Scan(&got); err != nil || got != n {
			t.Fatal(q, got, n, err)
		}
	}
	check("SELECT count(*) FROM tool_published_apps", 1)
	if done, err := s.CleanDeletionData(ctx, job); err != nil || done {
		t.Fatal("first batch", done, err)
	}
	check("SELECT count(*) FROM messages", 2)
	check("SELECT count(*) FROM message_chains", 2)
	check("SELECT count(*) FROM conversations", 2)
	for range 2 {
		if done, err := s.CleanDeletionData(ctx, job); err != nil || !done {
			t.Fatal("idempotent cleanup", done, err)
		}
	}
	check("SELECT count(*) FROM end_users", 2)
	check("SELECT count(*) FROM end_user_connections", 1)
	check("SELECT count(*) FROM message_chains", 1)
	for _, table := range []string{"conversations", "messages", "app_connections", "session_connections", "trace_app_config"} {
		check("SELECT count(*) FROM "+table, 1)
		var id string
		if err := s.Pool.QueryRow(ctx, "SELECT app_id::text FROM "+table).Scan(&id); err != nil || id != other {
			t.Fatal(table, id, err)
		}
	}
}

func TestDeletionOwnershipAndFinalization(t *testing.T) {
	s, sc := fixture(t)
	ctx := t.Context()
	app := uuid.NewString()
	exec := func(q string, args ...any) { t.Helper(); pgtest.Exec(t, s.Pool, q, args...) }
	exec(`INSERT INTO go_app_deletions(tenant_id,app_id) VALUES($1,$2)`, sc.Tenant, app)
	exec(`INSERT INTO end_users(tenant_id,app_id,type,session_id) VALUES(gen_random_uuid(),$1,'api','other')`, app)
	job, err := s.ClaimDeletion(ctx)
	if err != nil || job.Lease == "" {
		t.Fatal(job, err)
	}
	if owns, err := s.OwnsTraceFiles(ctx, job); err != nil || owns {
		t.Fatal("cross-tenant proof", err)
	}
	exec(`INSERT INTO end_users(tenant_id,app_id,type,session_id) VALUES($1,$2,'api','same')`, sc.Tenant, app)
	if owns, err := s.OwnsTraceFiles(ctx, job); err != nil || !owns {
		t.Fatal("missing proof", err)
	}
	exec(`UPDATE go_app_deletions SET pending_uploads=ARRAY['pending'] WHERE app_id=$1`, app)
	if done, err := s.FinishDeletion(ctx, job); !errors.Is(err, domain.ErrDeletionExpired) || done {
		t.Fatal("finished with pending files", done, err)
	}
	if owns, err := s.OwnsTraceFiles(ctx, job); err != nil || !owns {
		t.Fatal("lost end users", err)
	}
	exec(`UPDATE go_app_deletions SET pending_uploads='{}' WHERE app_id=$1`, app)
	if done, err := s.FinishDeletion(ctx, job); err != nil || !done {
		t.Fatal(done, err)
	}
	if _, err := s.OwnsTraceFiles(ctx, job); !errors.Is(err, domain.ErrDeletionExpired) {
		t.Fatal("old task kept ownership", err)
	}
	var count int
	if err := s.Pool.QueryRow(ctx, "SELECT count(*) FROM end_users WHERE app_id=$1", app).Scan(&count); err != nil || count != 1 {
		t.Fatal("foreign end user", count, err)
	}
}

func TestNetworkCleanupTransaction(t *testing.T) {
	s, sc := fixture(t)
	ctx := t.Context()
	exec := func(q string, args ...any) { t.Helper(); pgtest.Exec(t, s.Pool, q, args...) }
	create := func() {
		sc.App = uuid.NewString()
		exec(`insert into apps(id,tenant_id,name,mode,enable_api,enable_site) values ($1,$2,'remove','chat',true,true)`, sc.App, sc.Tenant)
	}
	create()
	if err := s.Remove(ctx, sc); err != nil {
		t.Fatal(err)
	}
	s.Cloud = true
	create()
	check := func(wantApp, wantLocal, wantNetwork bool) {
		t.Helper()
		var app, local, network bool
		err := s.Pool.QueryRow(ctx, `select exists(select 1 from apps where id=$1),
   exists(select 1 from go_app_deletions where app_id=$1),
   exists(select 1 from go_network_binding_cleanups where app_id=$1)`, sc.App).Scan(&app, &local, &network)
		if err != nil || app != wantApp || local != wantLocal || network != wantNetwork {
			t.Fatal(app, local, network, err)
		}
	}
	exec(`alter table go_network_binding_cleanups add constraint fail_stage check(false)`)
	if err := s.Remove(ctx, sc); err == nil {
		t.Fatal("failed staging committed deletion")
	}
	check(true, false, false)
	exec("alter table go_network_binding_cleanups drop constraint fail_stage")
	if err := s.Remove(ctx, sc); err != nil {
		t.Fatal(err)
	}
	check(false, true, true)
	claim := func(expect bool) domain.Deletion {
		t.Helper()
		j, err := s.ClaimNetworkCleanup(ctx)
		if err != nil || (j.Lease != "") != expect {
			t.Fatal(j, err)
		}
		return j
	}
	claim(false)
	due := func() { exec("update go_network_binding_cleanups set available_at=now()") }
	due()
	first := claim(true)
	if first.Tenant != sc.Tenant || first.App != sc.App || first.Attempt != 1 {
		t.Fatal(first)
	}
	claim(false)
	due()
	next := claim(true)
	if next.Lease == first.Lease || next.Attempt != 2 {
		t.Fatal(next)
	}
	if err := s.SettleNetworkCleanup(ctx, first, 0); !errors.Is(err, domain.ErrDeletionExpired) {
		t.Fatal(err)
	}
	if err := s.SettleNetworkCleanup(ctx, next, 15); err != nil {
		t.Fatal(err)
	}
	claim(false)
	due()
	if err := s.SettleNetworkCleanup(ctx, claim(true), 0); err != nil {
		t.Fatal(err)
	}
	check(false, true, false)
	claim(false)
}

func TestRetireWorkflowTool(t *testing.T) {
	s, sc := fixture(t)
	ctx := t.Context()
	sc.App = uuid.NewString()
	other := uuid.NewString()
	tool := func(app string) {
		id := uuid.NewString()
		pgtest.Exec(t, s.Pool, `INSERT INTO tool_workflow_providers(id,name,icon,app_id,user_id,tenant_id,description) VALUES($1,$2,'{}',$3,$4,$5,'')`, id, "tool_"+id, app, sc.Account, sc.Tenant)
		pgtest.Exec(t, s.Pool, `INSERT INTO tool_label_bindings(tool_id,tool_type,label_name) VALUES($1,'workflow','one'),($1,'api','two')`, id)
	}
	for _, id := range []string{sc.App, other} {
		pgtest.Exec(t, s.Pool, `INSERT INTO apps(id,tenant_id,name,mode,enable_api,enable_site) VALUES($1,$2,'tools','workflow',true,true)`, id, sc.Tenant)
		tool(id)
	}
	if err := s.Remove(ctx, sc); err != nil {
		t.Fatal(err)
	}
	check := func(apiLabels int) {
		t.Helper()
		var exists bool
		err := s.Pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM tool_workflow_providers)=1 AND
  (SELECT count(*) FROM tool_label_bindings WHERE tool_type='workflow')=1 AND
  (SELECT count(*) FROM tool_label_bindings WHERE tool_type='api')=$1 AND
  EXISTS (SELECT 1 FROM tool_label_bindings b JOIN tool_workflow_providers p ON b.tool_id=p.id::text WHERE p.app_id=$2 AND b.tool_type='workflow')`, apiLabels, other).Scan(&exists)
		if err != nil || !exists {
			t.Fatal(err, exists)
		}
	}
	check(2)
	// Jobs queued before immediate removal still have to retire the binding.
	tool(sc.App)
	job, err := s.ClaimDeletion(ctx)
	if err != nil || job.App != sc.App {
		t.Fatal(err)
	}
	if done, err := s.CleanDeletionData(ctx, job); err != nil || !done {
		t.Fatal(err, done)
	}
	check(3)
}
