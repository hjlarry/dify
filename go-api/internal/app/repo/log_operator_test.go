package repo_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/app/repo"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestLogOperatorScope(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Open(t)
	s := repo.Store{Pool: db}
	tenant, app, agent, hidden, flow, other := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, db, `INSERT INTO apps(id,tenant_id,name,mode,enable_api,enable_site)
  VALUES ($1,$2,'Agent','agent',true,true),($3,$2,'Hidden','agent',false,false),($4,$2,'Flow','workflow',true,true)`, app, tenant, hidden, flow)
	pgtest.Exec(t, db, `INSERT INTO agents(id,tenant_id,name,description,role,scope,source,app_id,backing_app_id)
 VALUES ($1,$2,'Roster','','','roster','agent_app',$3,$4)`, agent, tenant, app, hidden)
	reject := func(id string, byAgent bool) {
		t.Helper()
		if _, err := s.OperatorLogTarget(ctx, id, byAgent); !errors.Is(err, domain.ErrMissing) {
			t.Fatal(id, err)
		}
	}
	reject(hidden, false)
	reject(flow, true)
	reject(agent, false)
	reject(app, true)
	a, err := s.OperatorLogTarget(ctx, app, false)
	if err != nil || a.Target != agent || a.Tenant != tenant || a.Kind != "agent" {
		t.Fatal(a, err)
	}
	if target, err := s.ExportTarget(ctx, domain.Scope{Tenant: a.Tenant}, a.Kind, a.Target); err != nil || target.App != hidden {
		t.Fatal(target, err)
	}
	if _, err := s.ExportTarget(ctx, domain.Scope{Tenant: other}, a.Kind, a.Target); !errors.Is(err, domain.ErrMissing) {
		t.Fatal(err)
	}
	pgtest.Exec(t, db, "UPDATE agents SET status='archived' WHERE id=$1", agent)
	reject(agent, true)
	reject(app, false)
	reject(hidden, false)
	pgtest.Exec(t, db, "UPDATE apps SET status='disabled' WHERE id=$1", flow)
	reject(flow, false)
}
