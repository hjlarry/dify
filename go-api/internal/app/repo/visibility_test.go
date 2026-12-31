package repo_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func TestAgentBackingVisibility(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Open(t)
	q := sqlc.New(db)
	tenant, public, hidden, agent := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, db, `INSERT INTO tenants(id,name) VALUES($1,'Example')`, tenant)
	pgtest.Exec(t, db, `INSERT INTO apps(id,tenant_id,name,mode,enable_api,enable_site) VALUES($1,$3,'Public','agent',true,true),($2,$3,'Backing','agent',true,true)`, public, hidden, tenant)
	pgtest.Exec(t, db, `INSERT INTO agents(id,tenant_id,name,description,role,scope,source,app_id,backing_app_id) VALUES($1,$2,'Example','','','roster','agent_app',$3,$4)`, agent, tenant, public, hidden)
	verify := func(id string, visible bool) {
		t.Helper()
		check := func(name string, err error) {
			t.Helper()
			if visible && err != nil || !visible && !errors.Is(err, pgx.ErrNoRows) {
				t.Errorf("%s visible=%t err=%v", name, visible, err)
			}
		}
		_, err := q.LockApp(ctx, sqlc.LockAppParams{Tenant: tenant, App: id})
		check("writer", err)
		_, err = q.ConsoleAppMode(ctx, sqlc.ConsoleAppModeParams{Tenant: tenant, App: id})
		check("console", err)
		_, err = q.ConsoleTracePolicy(ctx, sqlc.ConsoleTracePolicyParams{Tenant: tenant, App: id})
		check("trace", err)
		_, err = q.OpenAppTarget(ctx, id)
		check("open", err)
		_, err = q.PublicAppInfo(ctx, sqlc.PublicAppInfoParams{Tenant: tenant, App: id})
		check("info", err)
		page, err := q.ExternalApps(ctx, []byte(fmt.Sprintf(`[{"tenantId":%q,"appId":%q}]`, tenant, id)))
		if err != nil || visible != (len(page) == 1) {
			t.Errorf("external visible=%t rows=%d err=%v", visible, len(page), err)
		}
		rows, err := q.NetworkAccessApps(ctx, sqlc.NetworkAccessAppsParams{Tenant: tenant, Ids: []string{id}})
		if err != nil || visible != (len(rows) == 1) {
			t.Errorf("network visible=%t rows=%d err=%v", visible, len(rows), err)
		}
	}
	verify(hidden, false)
	verify(public, true)
	view := sqlc.ReadAppsParams{Tenant: tenant, App: public, Mode: "agent", Detail: true, Unrestricted: true, PageLimit: 1}
	checkView := func() {
		t.Helper()
		rows, err := q.ReadApps(ctx, view)
		if err != nil || len(rows) != 1 || rows[0].BoundAgentID.String() != agent {
			t.Errorf("missing specific agent binding, rows=%d err=%v", len(rows), err)
		}
	}
	checkView()
	view.App, view.AgentID = hidden, agent
	checkView()
	pgtest.Exec(t, db, "UPDATE agents SET status='archived' WHERE id=$1", agent)
	verify(hidden, false)
	pgtest.Exec(t, db, "UPDATE agents SET app_id=NULL WHERE id=$1", agent)
	verify(hidden, false)
	pgtest.Exec(t, db, "UPDATE agents SET app_id=backing_app_id WHERE id=$1", agent)
	verify(hidden, true)
	pgtest.Exec(t, db, "UPDATE agents SET scope='workflow_only',source='workflow' WHERE id=$1", agent)
	verify(hidden, false)
	pgtest.Exec(t, db, "UPDATE agents SET tenant_id=$1 WHERE id=$2", uuid.NewString(), agent)
	verify(hidden, true)
	pgtest.Exec(t, db, "UPDATE agents SET tenant_id=$1,scope='roster',source='agent_app',app_id=NULL WHERE id=$2", tenant, agent)
	pgtest.Exec(t, db, "UPDATE apps SET mode='chat' WHERE id=$1", hidden)
	verify(hidden, true)
}
