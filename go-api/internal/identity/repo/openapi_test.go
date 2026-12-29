package repo

import (
	"errors"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestOpenWorkspaceAccess(t *testing.T) {
	db := pgtest.Open(t)
	s := New(db, t.TempDir())
	ctx := t.Context()
	account, tenant, archived, other := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, db, `INSERT INTO tenants(id,name,status,created_at) VALUES
 ($1,'Current','normal','2025-03-02'),($2,'Former','archive','2020-01-01'),($3,'Other','normal',now())`, tenant, archived, other)
	pgtest.Exec(t, db, `INSERT INTO tenant_account_joins(id,tenant_id,account_id,role,current) VALUES
 (gen_random_uuid(),$1,$3,'owner',true),(gen_random_uuid(),$2,$3,'normal',false)`, tenant, archived, account)
	ws, err := s.OpenMemberships(ctx, account)
	if err != nil || len(ws) != 2 || ws[0].ID != archived || ws[0].Status != "archive" || !ws[1].Current {
		t.Fatal(ws, err)
	}
	if live, err := s.Workspaces(ctx, account); err != nil || len(live) != 1 || live[0].ID != tenant {
		t.Fatal(live, err)
	}
	if x, err := s.OpenWorkspace(ctx, account, other); err != nil || x.Role != "" {
		t.Fatal(x, err)
	}
	if x, err := s.OpenWorkspace(ctx, account, tenant); err != nil || x.Role != "owner" || x.Name != "Current" {
		t.Fatal(x, err)
	}
	for _, id := range []string{uuid.NewString(), "bad"} {
		if _, err := s.OpenWorkspace(ctx, account, id); !errors.Is(err, domain.ErrOpenWorkspace) {
			t.Fatal(err)
		}
	}
}

func TestOpenKeyAccess(t *testing.T) {
	db := pgtest.Open(t)
	s := New(db, t.TempDir())
	ctx := t.Context()
	tenant, other, app, outside, token := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, db, `INSERT INTO tenants(id,name) VALUES($1,'Workspace'),($2,'Other')`, tenant, other)
	pgtest.Exec(t, db, `INSERT INTO apps(id,tenant_id,name,mode,enable_site,enable_api) VALUES
 ($1,$3,'One','chat',false,true),($2,$4,'Other','workflow',true,true)`, app, outside, tenant, other)
	pgtest.Exec(t, db, `INSERT INTO resource_access_tokens(id,tenant_id,name,track_id,token,created_by)
 VALUES ($1,$2,'Local','track','sk-test',gen_random_uuid())`, token, tenant)
	pgtest.Exec(t, db, `INSERT INTO resource_access_tokens_relation(id,token_id,resource_type,app_id)
 VALUES(gen_random_uuid(),$1,'app',$2),(gen_random_uuid(),$1,'app',$3)`, token, app, outside)
	if _, err := s.OpenKey(ctx, "sk-other"); !errors.Is(err, domain.ErrOpenKeyInvalid) {
		t.Fatal(err)
	}
	key, err := s.OpenKey(ctx, "sk-test")
	if err != nil || key.Tenant != tenant || key.Token != token {
		t.Fatal(key, err)
	}
	touched := func() bool {
		var used bool
		if err := db.QueryRow(ctx, "SELECT last_used_at IS NOT NULL FROM resource_access_tokens WHERE id=$1", token).Scan(&used); err != nil {
			t.Fatal(err)
		}
		return used
	}
	deny := func(w, id string) {
		t.Helper()
		g, err := s.AuthorizeKey(ctx, key, w, id)
		if !errors.Is(err, domain.ErrOpenResource) || g.Workspace.ID != "" || len(g.Apps) != 0 || touched() {
			t.Fatal(g, err)
		}
	}
	deny(other, app)
	deny(tenant, outside)
	pgtest.Exec(t, db, "UPDATE apps SET enable_api=false WHERE id=$1", app)
	deny("", app)
	g, err := s.AuthorizeKey(ctx, key, "", "")
	if err != nil || g.Workspace.ID != tenant || g.Workspace.Role != "" || len(g.Apps) != 1 || g.Apps[0] != app || !touched() {
		t.Fatal(g, err)
	}
	pgtest.Exec(t, db, "DELETE FROM resource_access_tokens_relation WHERE token_id=$1", token)
	pgtest.Exec(t, db, "UPDATE resource_access_tokens SET last_used_at=NULL WHERE id=$1", token)
	deny("", "")
	pgtest.Exec(t, db, "DELETE FROM resource_access_tokens WHERE id=$1", token)
	if _, err := s.AuthorizeKey(ctx, key, "", ""); !errors.Is(err, domain.ErrOpenKeyInvalid) {
		t.Fatal(err)
	}
}

func TestOpenAppTarget(t *testing.T) {
	db := pgtest.Open(t)
	s := New(db, t.TempDir())
	ctx := t.Context()
	tenant, app, maintainer, actor, agent, flow := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, db, `INSERT INTO tenants(id,name) VALUES($1,'Workspace')`, tenant)
	pgtest.Exec(t, db, `INSERT INTO apps(id,tenant_id,name,mode,enable_site,enable_api,maintainer,workflow_id,updated_at)
        VALUES($1,$2,'One','workflow',false,false,$3,$4,'2026-05-11 15:42:31.03')`, app, tenant, maintainer, flow)
	check := func(owner, bound string) {
		t.Helper()
		x, err := s.OpenApp(ctx, app)
		if err != nil || x.Enabled || x.AppID != app || x.TenantID != tenant || x.TenantStatus != "normal" || x.WorkflowID != flow ||
			x.Maintainer != owner || x.AgentID != bound || x.UpdatedAt == nil || x.UpdatedAt.Nanosecond() != 30000000 {
			t.Fatal(x, err)
		}
	}
	check(maintainer, "")
	pgtest.Exec(t, db, `UPDATE apps SET mode='agent' WHERE id=$1`, app)
	pgtest.Exec(t, db, `INSERT INTO agents(id,tenant_id,name,description,role,scope,source,app_id,created_by)
        VALUES($1,$2,'Bound','','','roster','agent_app',$3,$4)`, agent, tenant, app, actor)
	check(actor, agent)
	pgtest.Exec(t, db, `UPDATE agents SET status='archived' WHERE id=$1`, agent)
	check("", agent)
	pgtest.Exec(t, db, `UPDATE agents SET scope='workflow_only',backing_app_id=app_id,app_id=NULL WHERE id=$1`, agent)
	for _, id := range []string{app, "bad", uuid.NewString()} {
		if _, err := s.OpenApp(ctx, id); !errors.Is(err, domain.ErrOpenApp) {
			t.Fatal(id, err)
		}
	}
	pgtest.Exec(t, db, `DELETE FROM agents WHERE id=$1`, agent)
	pgtest.Exec(t, db, `UPDATE apps SET status='disabled' WHERE id=$1`, app)
	if _, err := s.OpenApp(ctx, app); !errors.Is(err, domain.ErrOpenApp) {
		t.Fatal(err)
	}
}

func TestOpenEndUser(t *testing.T) {
	db := pgtest.Open(t)
	ctx := t.Context()
	store := New(db, "")
	tenant, one, two, deploy := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, db, `INSERT INTO apps(id,tenant_id,name,mode,enable_site,enable_api)
        VALUES($1,$3,'A','workflow',false,true),($2,$3,'B','chat',false,true)`, one, two, tenant)
	session := "resource-token:" + uuid.NewString()
	pgtest.Exec(t, db, `INSERT INTO end_users(id,tenant_id,app_id,type,session_id) VALUES($1,$2,$3,'app-deploy',$4)`, deploy, tenant, one, session)
	var wg sync.WaitGroup
	ids := make([]string, 12)
	for i := range ids {
		wg.Go(func() {
			id, err := store.OpenEndUser(ctx, tenant, one, session)
			if err != nil {
				t.Error(err)
			}
			ids[i] = id
		})
	}
	wg.Wait()
	for _, id := range ids {
		if id == "" || id == deploy || id != ids[0] {
			t.Fatal("session identity conflict")
		}
	}
	for _, row := range []struct{ app, session string }{{one, "user@example.org"}, {two, session}} {
		id, err := store.OpenEndUser(ctx, tenant, row.app, row.session)
		if err != nil || id == ids[0] {
			t.Fatal(err)
		}
	}
	if _, err := store.OpenEndUser(ctx, uuid.NewString(), one, session); !errors.Is(err, domain.ErrAppMissing) {
		t.Fatal(err)
	}
	var n int
	if err := db.QueryRow(ctx, "SELECT count(*) FROM end_users WHERE type='openapi' AND NOT is_anonymous AND external_user_id=session_id").Scan(&n); err != nil || n != 3 {
		t.Fatal(n, err)
	}
}
