package repo_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/repo"
	"github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

type callPermissions struct {
	commercial.CommunityPorts
	mode, app, user string
	allow           map[string]bool
}

func (a *callPermissions) WebAppAccessMode(_ context.Context, id string) (string, error) {
	if a.mode == "offline" || id != a.app {
		return "", errors.New("unavailable")
	}
	return a.mode, nil
}
func (a *callPermissions) CheckAppAccess(_ context.Context, tenant, app, user, kind string) (bool, error) {
	return app == a.app && user == a.user && kind == "account", nil
}
func (a *callPermissions) CheckAccess(_ context.Context, tenant, user, scene, kind, id string) (bool, error) {
	return user == a.user && a.allow[scene+"/"+kind+"/"+id], nil
}

func TestCallPolicyRootActor(t *testing.T) {
	s := repo.Runs{Pool: pgtest.Open(t)}
	p := testCallParent(t, s)
	exec := func(q string, args ...any) { t.Helper(); pgtest.Exec(t, s.Pool, q, args...) }
	exec(`INSERT INTO agents(id,tenant_id,name,description,role,scope,source) VALUES($1,$2,'parent','','','workflow_only','workflow')`, p.Agent, p.Tenant)
	auth := &callPermissions{app: p.App, user: uuid.NewString(), mode: "public"}
	policy := usecase.CallPolicy{Store: s, Enterprise: auth}
	check := func(parent domain.CallParent, want error) {
		t.Helper()
		v, err := policy.Parent(t.Context(), parent)
		if !errors.Is(err, want) || err == nil && v.RootApp != p.App {
			t.Fatal(err, want, v)
		}
	}
	check(p, nil)
	exec(`UPDATE apps SET enable_api=false WHERE id=$1`, p.App)
	check(p, domain.ErrCallParentDenied)
	exec(`UPDATE agent_call_parent_runs SET config=jsonb_set(config,'{entry_point}','"web-app"') WHERE id=$1`, p.ID)
	check(p, nil)
	auth.mode = "private"
	check(p, domain.ErrCallParentDenied)
	exec(`INSERT INTO accounts(id,name,email,status) VALUES($1,'user','child@example.org','active')`, auth.user)
	exec(`UPDATE end_users SET account_id=$1 WHERE id=$2`, auth.user, p.User)
	check(p, nil)
	auth.mode = "offline"
	check(p, domain.ErrCallPolicy)
	auth.mode = "sso_verified"
	check(p, domain.ErrCallParentDenied)
	auth.mode = "private_all"
	child := domain.CallParent{Principal: p.Principal, ID: uuid.NewString(), Root: p.Root, Agent: uuid.NewString(), Conversation: uuid.NewString(), Surface: "agent_app", Config: domain.CallConfig{Snapshot: uuid.NewString(), Targets: []domain.CallTarget{}}, Deadline: time.Now().Add(time.Hour)}
	child.App, child.Call = uuid.NewString(), child.ID
	exec(`INSERT INTO apps(id,tenant_id,name,mode,enable_site,enable_api) VALUES($1,$2,'Child','agent',false,false)`, child.App, p.Tenant)
	exec(`INSERT INTO agents(id,tenant_id,name,description,role,scope,source,app_id) VALUES($1,$2,'child','','','roster','agent_app',$3)`, child.Agent, p.Tenant, child.App)
	exec(`INSERT INTO agent_call_parent_runs(id,tenant_id,app_id,root_run_id,parent_agent_id,principal_kind,principal_id,surface,deadline_at,conversation_id,parent_call_id,config)
        VALUES($1,$2,$3,$4,$5,'end_user',$6,'agent_app',$7,$8,$1,$9)`, child.ID, p.Tenant, child.App, p.Root, child.Agent, p.User, child.Deadline, child.Conversation, child.Config)
	check(child, domain.ErrCallParentDenied)
	exec(`INSERT INTO agent_calls(id,tenant_id,parent_run_id,root_run_id,target_kind,target_id,idempotency_digest,request_fingerprint,status,context_id,snapshot_id,dispatch_token,created_at,material_ids)
        VALUES($1,$2,$3,$4,'dify',$5,'hash','fp','running',$6,$7,gen_random_uuid(),now(),'[]')`, child.ID, p.Tenant, p.ID, p.Root, child.Agent, child.Conversation, child.Config.Snapshot)
	check(child, nil)
	exec(`UPDATE accounts SET status='banned' WHERE id=$1`, auth.user)
	check(child, domain.ErrCallParentDenied)
	exec(`UPDATE accounts SET status='active' WHERE id=$1`, auth.user)
	exec(`UPDATE agent_calls SET stop_requested_at=now() WHERE id=$1`, child.ID)
	check(child, domain.ErrCallParentDenied)
}

func TestCallPolicyAccount(t *testing.T) {
	ctx := t.Context()
	s := repo.Runs{Pool: pgtest.Open(t)}
	p := testCallParent(t, s)
	p.Role = "account"
	exec := func(q string, args ...any) { t.Helper(); pgtest.Exec(t, s.Pool, q, args...) }
	exec(`UPDATE agent_call_parent_runs SET principal_kind='account' WHERE id=$1`, p.ID)
	exec(`INSERT INTO accounts(id,name,email,status) VALUES($1,'viewer','view@example.org','active')`, p.User)
	exec(`INSERT INTO tenant_account_joins(tenant_id,account_id,role)VALUES($1,$2,'normal')`, p.Tenant, p.User)
	target := domain.CallTarget{Kind: "dify", ID: uuid.NewString()}
	version := uuid.NewString()
	p.Config.Targets = []domain.CallTarget{target}
	exec(`INSERT INTO agents(id,tenant_id,name,description,role,scope,source,active_config_snapshot_id,active_config_has_model)
        VALUES($1,$2,'parent','','','workflow_only','workflow',NULL,false),($3,$2,'child','','','roster','roster',$4,true)`, p.Agent, p.Tenant, target.ID, version)
	exec(`INSERT INTO agent_config_snapshots(id,tenant_id,agent_id,version,config_snapshot) VALUES($1,$2,$3,1,$4)`, version, p.Tenant, target.ID, callSoul)
	auth := &callPermissions{app: p.App, user: p.User, allow: map[string]bool{}}
	policy := usecase.CallPolicy{Store: s, Enterprise: auth}
	parent := func(want error) domain.CallActor {
		t.Helper()
		actor, err := policy.Parent(ctx, p)
		if !errors.Is(err, want) {
			t.Fatal("parent permission", err, want)
		}
		return actor
	}
	child := func(want error) {
		t.Helper()
		release, err := policy.Resolve(ctx, p, parent(nil), target, "")
		if !errors.Is(err, want) || want == nil && release.Snapshot != version || want != nil && release.Config != "" {
			t.Fatal("target permission", err, want)
		}
	}
	parent(domain.ErrCallParentDenied)
	exec(`UPDATE tenant_account_joins SET role='editor' WHERE account_id=$1`, p.User)
	child(nil)
	policy.RBAC = true
	parent(domain.ErrCallParentDenied)
	auth.allow["app_test_and_run/app/"+p.App] = true
	child(domain.ErrTargetForbidden)
	auth.allow["agent_test_and_run/agent/"+target.ID] = true
	child(nil)
	clear(auth.allow)
	exec(`UPDATE apps SET maintainer=$1 WHERE id=$2`, p.User, p.App)
	child(domain.ErrTargetForbidden)
	exec(`UPDATE agents SET created_by=$1 WHERE id=$2`, p.User, target.ID)
	child(nil)
	exec(`DELETE FROM tenant_account_joins WHERE account_id=$1`, p.User)
	parent(domain.ErrCallParentDenied)
}
