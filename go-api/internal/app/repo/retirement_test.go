package repo_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestAppAgentRetirement(t *testing.T) {
	store, sc := fixture(t)
	ctx := t.Context()
	exec := func(q string, args ...any) { t.Helper(); pgtest.Exec(t, store.Pool, q, args...) }
	check := func(n int, q string, args ...any) {
		t.Helper()
		var got int
		if err := store.Pool.QueryRow(ctx, q, args...).Scan(&got); err != nil || got != n {
			t.Fatalf("%s got %d want %d: %v", q, got, n, err)
		}
	}
	newApp := func(mode string) string {
		id := uuid.NewString()
		exec("INSERT INTO apps(id,tenant_id,name,mode,enable_api,enable_site) VALUES($1,$2,'test',$3,true,true)", id, sc.Tenant, mode)
		return id
	}
	app, other, hidden, backing := newApp("workflow"), newApp("advanced-chat"), newApp("agent"), newApp("agent")
	agent := func(kind, app, hidden string) string {
		id := uuid.NewString()
		exec(`INSERT INTO agents(id,tenant_id,name,description,role,scope,source,app_id,backing_app_id)
		VALUES($1,$2,$3,'','',$4,'agent_app',$5,nullif($6,'')::uuid)`, id, sc.Tenant, id, kind, app, hidden)
		exec(`INSERT INTO agent_skill_bindings(id,tenant_id,agent_id,skill_id,priority) VALUES(gen_random_uuid(),$1,$2,gen_random_uuid(),1)`, sc.Tenant, id)
		exec(`INSERT INTO agent_home_snapshots(id,tenant_id,agent_id,snapshot_ref) VALUES(gen_random_uuid(),$1,$2,'home')`, sc.Tenant, id)
		return id
	}
	orphan, shared, roster := agent("workflow_only", app, hidden), agent("workflow_only", app, ""), agent("roster", backing, "")
	bind := func(owner, agent, kind string) {
		id := uuid.NewString()
		exec(`INSERT INTO workflows(id,tenant_id,app_id,type,version,graph,features,created_by,updated_at) VALUES($1,$2,$3,'workflow','historic','{}','{}',$4,now())`, id, sc.Tenant, owner, sc.Account)
		exec(`INSERT INTO workflow_agent_node_bindings(id,tenant_id,app_id,workflow_id,workflow_version,node_id,binding_type,agent_id,node_job_config)
			VALUES(gen_random_uuid(),$1,$2,$3,'historic','node',$4,$5,'{}')`, sc.Tenant, owner, id, kind, agent)
	}
	bind(app, orphan, "inline_agent")
	bind(other, shared, "inline_agent")
	bind(other, roster, "roster_agent")
	space := func(app string, agents ...string) string {
		id := uuid.NewString()
		exec(`INSERT INTO agent_workspaces(id,tenant_id,app_id,owner_type,owner_id,owner_scope_key,backend_workspace_ref)
		  VALUES($1,$2,$3,'conversation',gen_random_uuid(),'root','workspace')`, id, sc.Tenant, app)
		for _, a := range agents {
			exec(`INSERT INTO agent_workspace_bindings(id,tenant_id,app_id,workspace_id,agent_id,agent_config_version_id,agent_config_version_kind,backend_binding_ref)
			  VALUES(gen_random_uuid(),$1,$2,$3,$4,gen_random_uuid(),'snapshot','binding')`, sc.Tenant, app, id, a)
		}
		return id
	}
	owned := space(app, roster)
	sibling := space(other, roster, shared)
	exclusive := space(other, roster)
	sc.App = app
	exec(`CREATE FUNCTION reject_removal() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN RAISE EXCEPTION 'forced rollback'; END$$;
		CREATE TRIGGER reject_removal BEFORE DELETE ON apps FOR EACH ROW WHEN (OLD.mode='workflow') EXECUTE FUNCTION reject_removal()`)
	if err := store.Remove(ctx, sc); err == nil {
		t.Fatal("expected forced rollback")
	}
	check(4, "SELECT count(*) FROM apps")
	check(0, "SELECT count(*) FROM go_app_deletions")
	check(0, "SELECT count(*) FROM go_agent_collection")
	check(3, "SELECT count(*) FROM agents WHERE status='active'")
	check(3, "SELECT count(*) FROM workflow_agent_node_bindings")
	check(3, "SELECT count(*) FROM agent_workspaces WHERE status='active'")
	exec("DROP TRIGGER reject_removal ON apps")
	if err := store.Remove(ctx, sc); err != nil {
		t.Fatal(err)
	}
	check(0, "SELECT count(*) FROM apps WHERE id=$1 OR id=$2", app, hidden)
	check(2, "SELECT count(*) FROM go_app_deletions WHERE app_id=$1 OR app_id=$2", app, hidden)
	check(2, "SELECT count(*) FROM workflow_agent_node_bindings WHERE app_id=$1", other)
	check(1, "SELECT count(*) FROM agents WHERE id=$1 AND status='archived' AND archived_by=$2", orphan, sc.Account)
	check(2, "SELECT count(*) FROM agents WHERE status='active'")
	check(1, "SELECT count(*) FROM agent_workspaces WHERE id=$1 AND active_guard IS NULL AND status='retired'", owned)
	check(2, "SELECT count(*) FROM agent_skill_bindings")
	sc.App = backing
	sc.Agent = shared
	if err := store.Remove(ctx, sc); !errors.Is(err, domain.ErrMissing) {
		t.Fatal("wrong roster identity", err)
	}
	pat := uuid.NewString()
	exec(`INSERT INTO personal_access_tokens(id,account_id,name,secret_digest,secret_last_four,resource_scope_mode,workspace_scope_mode,version)
        VALUES($1,$2,'agent',repeat('a',64),'0000','all','all',1)`, pat, sc.Account)
	exec("UPDATE agents SET difyctl_pat_id=$1 WHERE id=$2", pat, roster)
	exec(`INSERT INTO agent_config_snapshots(id,tenant_id,agent_id,version,config_snapshot)
        VALUES(gen_random_uuid(),$1,$2,1,'{}')`, sc.Tenant, roster)
	sc.Agent = roster
	if err := store.Remove(ctx, sc); err != nil {
		t.Fatal(err)
	}
	check(2, "SELECT count(*) FROM workflow_agent_node_bindings WHERE app_id=$1", other)
	check(1, "SELECT count(*) FROM agent_workspaces WHERE id=$1 AND status='active'", sibling)
	check(1, "SELECT count(*) FROM agent_workspaces WHERE id=$1 AND status='retired'", exclusive)
	check(1, "SELECT count(*) FROM agent_workspace_bindings WHERE status='active' AND agent_id=$1", shared)
	check(2, "SELECT count(*) FROM agent_home_snapshots WHERE status='retired' AND retired_at IS NOT NULL")
	check(1, "SELECT count(*) FROM agent_skill_bindings WHERE agent_id=$1", shared)
	check(2, "SELECT count(*) FROM go_agent_collection WHERE kind='agent'")
	purge := func(want int64) {
		t.Helper()
		if n, err := store.PurgeArchivedAgents(ctx); err != nil || n != want {
			t.Fatalf("purged %d, want %d: %v", n, want, err)
		}
	}
	purge(0)
	// Remote cleanup acknowledgements are independent. Neither one on its
	// own allows local configuration or token removal.
	exec("DELETE FROM agent_home_snapshots WHERE agent_id=$1", roster)
	purge(0)
	check(1, "SELECT count(*) FROM personal_access_tokens WHERE id=$1 AND revoked_at IS NULL", pat)
	exec("DELETE FROM agent_workspace_bindings WHERE agent_id=$1 AND status='retired'", roster)
	legacy := uuid.NewString()
	exec(`INSERT INTO agents(id,tenant_id,name,description,role,scope,source,status)
        VALUES($1,$2,'history','','','roster','agent_app','archived')`, legacy, sc.Tenant)
	exec(`CREATE FUNCTION reject_purge() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'retry'; END; $$;
        CREATE TRIGGER reject_purge BEFORE DELETE ON agents FOR EACH ROW EXECUTE FUNCTION reject_purge()`)
	if _, err := store.PurgeArchivedAgents(ctx); err == nil {
		t.Fatal("purge should roll back")
	}
	check(1, "SELECT count(*) FROM personal_access_tokens WHERE id=$1 AND revoked_at IS NULL", pat)
	check(1, "SELECT count(*) FROM agent_config_snapshots WHERE agent_id=$1", roster)
	exec("DROP TRIGGER reject_purge ON agents")
	purge(1)
	purge(0)
	check(1, "SELECT count(*) FROM go_agent_collection WHERE kind='agent' AND resource_id=$1", orphan)
	check(1, "SELECT count(*) FROM personal_access_tokens WHERE id=$1 AND revoked_at IS NOT NULL", pat)
	check(0, "SELECT count(*) FROM agent_config_snapshots WHERE agent_id=$1", roster)
	check(0, "SELECT count(*) FROM agents WHERE id=$1", roster)
	check(1, "SELECT count(*) FROM agents WHERE id=$1 AND status='archived'", legacy)
	check(2, "SELECT count(*) FROM workflow_agent_node_bindings WHERE app_id=$1", other)
	sc.App, sc.Agent = other, ""
	if err := store.Remove(ctx, sc); err != nil {
		t.Fatal(err)
	}
	check(0, "SELECT count(*) FROM agent_workspaces WHERE status='active'")
	check(0, "SELECT count(*) FROM agents WHERE status='active'")
}

func TestRemovalFollowsAppExecutionOwnership(t *testing.T) {
	store, sc := fixture(t)
	ctx := t.Context()
	exec := func(q string, args ...any) { t.Helper(); pgtest.Exec(t, store.Pool, q, args...) }
	sc.App = uuid.NewString()
	child, other := uuid.NewString(), uuid.NewString()
	exec("INSERT INTO apps(id,tenant_id,name,mode,enable_api,enable_site) VALUES($1,$2,'caller','workflow',true,true)", sc.App, sc.Tenant)
	want := map[string]string{}
	workspace := func(kind, owner string, retire bool) string {
		id, binding := uuid.NewString(), uuid.NewString()
		exec(`INSERT INTO agent_workspaces(id,tenant_id,app_id,owner_type,owner_id,owner_scope_key,backend_workspace_ref)
		 VALUES($1,$2,$3,$4,$5,'root','backend')`, id, sc.Tenant, child, kind, owner)
		exec(`INSERT INTO agent_workspace_bindings(id,tenant_id,app_id,workspace_id,agent_id,agent_config_version_id,agent_config_version_kind,backend_binding_ref)
		 VALUES($1,$2,$3,$4,gen_random_uuid(),gen_random_uuid(),'snapshot','binding')`, binding, sc.Tenant, child, id)
		want[id] = "active"
		if retire {
			want[id] = "retired"
		}
		return binding
	}
	for _, root := range []string{sc.App, other, ""} {
		run := uuid.NewString()
		binding := workspace("workflow_run", run, root != other)
		exec(`INSERT INTO workflow_runs(id,tenant_id,app_id,workflow_id,type,triggered_from,version,status,created_by_role,created_by)
		 VALUES($1,$2,$3,gen_random_uuid(),'workflow','app-run','v','succeeded','account',$4)`, run, sc.Tenant, sc.App, sc.Account)
		exec(`INSERT INTO workflow_node_executions(tenant_id,app_id,workflow_id,triggered_from,index,node_id,node_type,title,status,created_by_role,created_by,workflow_run_id,agent_workspace_binding_id,process_data)
		 VALUES($1,$2,gen_random_uuid(),'workflow-tool',1,'id','agent','Agent','succeeded','account',$3,$4,$5,jsonb_build_object('workflow_tool_root_app_id',nullif($6::text,''))::text)`, sc.Tenant, child, sc.Account, run, binding, root)
	}
	for _, kind := range []string{"dify", "temporary"} {
		id := uuid.NewString()
		owner, caller := "conversation", sc.App
		if kind == "temporary" {
			owner, caller = "agent_call_context", child
		}
		workspace(owner, id, true)
		exec(`INSERT INTO agent_call_contexts(id,tenant_id,app_id,parent_agent_id,principal_kind,principal_id,surface,target_kind,target_id,generation)
		VALUES($1,$2,$3,gen_random_uuid(),'account',$4,'api',$5,gen_random_uuid(),1)`, id, sc.Tenant, caller, sc.Account, kind)
		if kind == "temporary" {
			exec(`WITH p AS (INSERT INTO agent_call_parent_runs(id,tenant_id,app_id,root_run_id,parent_agent_id,principal_kind,principal_id,surface,deadline_at)
			 VALUES(gen_random_uuid(),$1,$2,gen_random_uuid(),gen_random_uuid(),'account',$3,'api',now()) RETURNING *)
			 INSERT INTO agent_calls(id,tenant_id,parent_run_id,root_run_id,target_kind,target_id,idempotency_digest,request_fingerprint,status,context_id,material_ids,created_at)
			 SELECT gen_random_uuid(),tenant_id,id,root_run_id,'temporary',gen_random_uuid(),'key','hash','completed',$4,'[]',now() FROM p`, sc.Tenant, sc.App, sc.Account, id)
		}
	}
	workspace("conversation", uuid.NewString(), false)
	if err := store.Remove(ctx, sc); err != nil {
		t.Fatal(err)
	}
	for id, status := range want {
		var state, binding string
		err := store.Pool.QueryRow(ctx, `SELECT w.status,b.status FROM agent_workspaces w JOIN agent_workspace_bindings b ON b.workspace_id=w.id WHERE w.id=$1`, id).Scan(&state, &binding)
		if err != nil || state != status || binding != status {
			t.Fatalf("workspace %s status %s, binding %s, want %s: %v", id, state, binding, status, err)
		}
	}
}

func TestWorkspaceAppCleanup(t *testing.T) {
	s, sc := fixture(t)
	ctx := t.Context()
	exec := func(q string, args ...any) { t.Helper(); pgtest.Exec(t, s.Pool, q, args...) }
	foreign, other := uuid.NewString(), uuid.NewString()
	app, hidden, roster := uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec(`INSERT INTO apps(id,tenant_id,name,mode,enable_api,enable_site) VALUES
 ($1,$2,'Flow','workflow',true,true),($3,$2,'Private','agent',false,false),($4,$2,'Roster','agent',true,true),($5,$6,'Other','agent',true,true)`, app, sc.Tenant, hidden, roster, foreign, other)
	exec(`INSERT INTO agents(id,tenant_id,name,description,role,scope,source,app_id,backing_app_id) VALUES
 (gen_random_uuid(),$1,'Node','','','workflow_only','agent_app',$2,$3),(gen_random_uuid(),$1,'Roster','','','roster','agent_app',$4,NULL)`, sc.Tenant, app, hidden, roster)
	ids, err := s.WorkspaceCleanupApps(ctx, sc.Tenant)
	if err != nil || len(ids) != 3 || ids[2] != hidden {
		t.Fatal(ids, err)
	}
	for range 2 {
		for _, id := range append(ids, foreign) {
			if err := s.RemoveWorkspaceApp(ctx, sc.Tenant, id); err != nil {
				t.Fatal(id, err)
			}
		}
	}
	var ok bool
	err = s.Pool.QueryRow(ctx, `SELECT NOT EXISTS(SELECT 1 FROM apps WHERE tenant_id=$1)
  AND EXISTS(SELECT 1 FROM apps WHERE tenant_id=$2 AND id=$3)
  AND (SELECT count(*) FROM agents WHERE tenant_id=$1 AND status='archived' AND archived_by IS NULL)=2
  AND (SELECT count(*) FROM go_app_deletions WHERE tenant_id=$1)=3
  AND (SELECT count(*) FROM go_agent_collection WHERE tenant_id=$1 AND kind='agent')=2
  AND NOT EXISTS(SELECT 1 FROM go_app_deletions WHERE app_id=$3)`, sc.Tenant, other, foreign).Scan(&ok)
	if err != nil || !ok {
		t.Fatal("cleanup scope", err)
	}
}

func TestWorkspaceAgentRetirement(t *testing.T) {
	s, sc := fixture(t)
	ctx := t.Context()
	exec := func(sql string, args ...any) { t.Helper(); pgtest.Exec(t, s.Pool, sql, args...) }
	tenant, id, space, app, other := sc.Tenant, uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec(`INSERT INTO agents(id,tenant_id,name,description,role,scope,source,backing_app_id) VALUES
 ($1,$2,'Old','','','workflow_only','agent_app',$3),(gen_random_uuid(),$4,'Other','','','roster','agent_app',NULL)`, id, tenant, app, other)
	exec("INSERT INTO agent_skill_binding_snapshots(id,tenant_id,agent_id,config_snapshot_id,skill_id,priority) VALUES(gen_random_uuid(),$1,$2,gen_random_uuid(),gen_random_uuid(),1)", tenant, id)
	exec("INSERT INTO agent_home_snapshots(id,tenant_id,agent_id,snapshot_ref) VALUES(gen_random_uuid(),$1,$2,'home')", tenant, id)
	exec("INSERT INTO agent_workspaces(id,tenant_id,app_id,owner_type,owner_id,owner_scope_key,backend_workspace_ref) VALUES($1,$2,$3,'conversation',gen_random_uuid(),'root','space')", space, tenant, app)
	exec(`INSERT INTO agent_workspace_bindings(id,tenant_id,app_id,workspace_id,agent_id,agent_config_version_id,agent_config_version_kind,backend_binding_ref)
 VALUES(gen_random_uuid(),$1,$2,$3,$4,gen_random_uuid(),'snapshot','binding')`, tenant, app, space, id)
	for range 2 {
		if err := s.RetireWorkspaceAgents(ctx, tenant); err != nil {
			t.Fatal(err)
		}
	}
	var ok bool
	err := s.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM agents WHERE id=$1 AND status='archived' AND archived_at IS NOT NULL)
 AND EXISTS(SELECT 1 FROM agents WHERE tenant_id=$2 AND status='active')
 AND EXISTS(SELECT 1 FROM agent_workspaces WHERE id=$3 AND status='retired' AND active_guard IS NULL)
 AND EXISTS(SELECT 1 FROM agent_workspace_bindings WHERE workspace_id=$3 AND status='retired')
 AND EXISTS(SELECT 1 FROM agent_home_snapshots WHERE agent_id=$1 AND status='retired')
 AND NOT EXISTS(SELECT 1 FROM agent_skill_binding_snapshots WHERE agent_id=$1)
 AND (SELECT count(*) FROM go_app_deletions WHERE app_id=$4)=1
 AND (SELECT count(*) FROM go_agent_collection WHERE resource_id=$1 AND kind='agent')=1`, id, other, space, app).Scan(&ok)
	if err != nil || !ok {
		t.Fatal(err)
	}
	if n, err := s.PurgeArchivedAgents(ctx); n != 0 || err != nil {
		t.Fatal("deleted before remote acknowledgment", n, err)
	}
}
