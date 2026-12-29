package repo_test

import (
	"errors"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/repo"
)

func childDispatch(t *testing.T, s repo.Runs) domain.CallWork {
	t.Helper()
	p, tgt := callableParent(t, s)
	w := queuedCall(t, s, p, tgt)
	d := dispatchDecision()
	pgtest.Exec(t, s.Pool, `INSERT INTO agents(id,tenant_id,name,description,role,scope,source,active_config_snapshot_id,active_config_has_model,created_by)
 VALUES($1,$2,'Child','Details','','roster','roster',$3,true,$4)`, tgt.ID, p.Tenant, d.Snapshot, uuid.NewString())
	pgtest.Exec(t, s.Pool, `INSERT INTO agent_config_snapshots(id,tenant_id,agent_id,version,config_snapshot) VALUES($1,$2,$3,1,$4)`, d.Snapshot, p.Tenant, tgt.ID, callSoul)
	active, err := s.ClaimCall(t.Context(), w, d)
	if err != nil || active.ID == "" {
		t.Fatal(err)
	}
	return active
}

func TestAgentCallRuntimeApp(t *testing.T) {
	s := repo.Runs{Pool: pgtest.Open(t)}
	w := childDispatch(t, s)
	ctx := t.Context()
	icon := uuid.NewString()
	pgtest.Exec(t, s.Pool, `UPDATE agents SET icon_type='image',icon=$1 WHERE id=$2`, icon, w.Record.Target.ID)
	pgtest.Exec(t, s.Pool, `INSERT INTO upload_files(id,tenant_id,storage_type,key,name,size,extension,created_by)
 VALUES($1,gen_random_uuid(),'local','key','pic',10,'png',gen_random_uuid())`, icon)
	if _, err := s.EnsureCallApp(ctx, w.CallPermit); !errors.Is(err, domain.CallError("native_runtime_app_unavailable")) {
		t.Fatal(err)
	}
	pgtest.Exec(t, s.Pool, `UPDATE upload_files SET tenant_id=$1 WHERE id=$2`, w.Parent.Tenant, icon)
	var wg sync.WaitGroup
	apps := make(chan string, 4)
	for range 4 {
		wg.Go(func() {
			release, err := s.EnsureCallApp(ctx, w.CallPermit)
			if err != nil || release.Snapshot != w.Record.Snapshot || release.Agent != w.Record.Target.ID {
				t.Error("create", err)
			}
			apps <- release.App
		})
	}
	wg.Wait()
	close(apps)
	id := <-apps
	if !domain.CallUUID(id) {
		t.Fatal(id)
	}
	for got := range apps {
		if got != id {
			t.Fatal("duplicate apps")
		}
	}
	var valid bool
	if err := s.Pool.QueryRow(ctx, `SELECT a.id=$1 AND g.app_id IS NULL AND a.mode='agent' AND NOT a.enable_site AND NOT a.enable_api
 AND c.app_id=a.id AND a.maintainer=g.created_by AND c.created_by=a.maintainer AND a.icon=g.icon AND a.description=g.description
 FROM agents g JOIN apps a ON a.id=g.backing_app_id JOIN app_model_configs c ON c.id=a.app_model_config_id WHERE g.id=$2`, id, w.Record.Target.ID).Scan(&valid); err != nil || !valid {
		t.Fatal(valid, err)
	}
	pgtest.Exec(t, s.Pool, `UPDATE apps SET status='disabled' WHERE id=$1`, id)
	if _, err := s.EnsureCallApp(ctx, w.CallPermit); !errors.Is(err, domain.CallError("native_app_unavailable")) {
		t.Fatal(err)
	}
	pgtest.Exec(t, s.Pool, `UPDATE agents SET backing_app_id=gen_random_uuid() WHERE id=$1`, w.Record.Target.ID)
	if _, err := s.EnsureCallApp(ctx, w.CallPermit); !errors.Is(err, domain.CallError("native_app_unavailable")) {
		t.Fatal(err)
	}
	var count int
	if err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM apps WHERE mode='agent'`).Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
}
