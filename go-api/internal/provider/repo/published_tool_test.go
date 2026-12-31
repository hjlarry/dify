package repo_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/provider/repo"
)

func TestWorkflowToolPublicationLock(t *testing.T) {
	db := pgtest.Open(t)
	s := repo.Store{Pool: db}
	sc := domain.Scope{Tenant: uuid.NewString(), Account: uuid.NewString()}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	app, old, next := uuid.NewString(), uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, db, `INSERT INTO apps(id,tenant_id,workflow_id,name,mode,enable_site,enable_api) VALUES($1,$2,$3,'App','workflow',true,true)`, app, sc.Tenant, old)
	for key, version := range map[string]string{old: "first", next: "second"} {
		pgtest.Exec(t, db, `INSERT INTO workflows(id,tenant_id,app_id,created_by,type,version,graph,features,updated_at) VALUES($1,$2,$3,$4,'workflow',$5,'{}','{}',now())`, key, sc.Tenant, app, sc.Account, version)
	}
	r := domain.StoredProvider{Name: "lookup", Icon: "{}", Labels: []string{"one", "one"}, Workflow: domain.WorkflowTool{App: app, Parameters: "[]"}}
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(t.Context()) }()
	if _, err = tx.Exec(ctx, "UPDATE apps SET workflow_id=$1 WHERE id=$2", next, app); err != nil {
		t.Fatal(err)
	}
	type outcome struct {
		key string
		err error
	}
	result := make(chan outcome, 1)
	go func() {
		key, err := s.PublishTool(ctx, sc, r, func(record domain.StoredProvider) error {
			if record.Workflow.Version != "second" {
				return errors.New("checked stale graph")
			}
			return nil
		})
		result <- outcome{key, err}
	}()
	// Wait for an actual row lock conflict, not an assumed goroutine delay.
	for {
		var blocked bool
		err = db.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE datname=current_database() AND $1=ANY(pg_blocking_pids(pid)))", int32(tx.Conn().PgConn().PID())).Scan(&blocked)
		if err != nil {
			t.Fatal(err)
		}
		if blocked {
			break
		}
		select {
		case out := <-result:
			t.Fatalf("publication bypassed lock: %v", out.err)
		case <-time.After(5 * time.Millisecond):
		}
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	out := <-result
	if out.err != nil {
		t.Fatal(out.err)
	}
	key := out.key
	load := func() domain.StoredProvider {
		t.Helper()
		got, err := s.PublishedTool(ctx, sc.Tenant, key, "")
		if err != nil || got.Workflow.Version != "second" || got.Name != "lookup" || len(got.Labels) != 1 || got.Labels[0] != "one" {
			t.Fatalf("wrong tool %v %v", got, err)
		}
		return got
	}
	if !load().Workflow.Synced {
		t.Fatal("new publication out of sync")
	}
	pgtest.Exec(t, db, "UPDATE apps SET workflow_id=$1 WHERE id=$2", old, app)
	if load().Workflow.Synced {
		t.Fatal("pin lost")
	}
	check := func(domain.StoredProvider) error { return nil }
	if _, err := s.PublishTool(ctx, sc, r, check); !errors.Is(err, domain.ErrInvalid) {
		t.Fatal(err)
	}
	r.ID, r.Workflow.App, r.Name = key, "", "renamed"
	r.Labels = []string{strings.Repeat("X", 41)}
	if _, err := s.PublishTool(ctx, sc, r, check); !errors.Is(err, domain.ErrInvalid) {
		t.Fatal(err)
	}
	load()
	r.Labels = nil
	if _, err := s.PublishTool(ctx, sc, r, func(domain.StoredProvider) error { return domain.ErrInvalid }); !errors.Is(err, domain.ErrInvalid) {
		t.Fatal(err)
	}
	load()
	foreign := domain.Scope{Tenant: uuid.NewString(), Account: sc.Account}
	if err := s.UnpublishTool(ctx, foreign, key); !errors.Is(err, domain.ErrMissing) {
		t.Fatal(err)
	}
	load()
	if _, err := s.PublishTool(ctx, sc, r, check); err != nil {
		t.Fatal(err)
	}
	got, err := s.PublishedTool(ctx, sc.Tenant, "", app)
	if err != nil || got.ID != key || got.Workflow.Version != "first" || len(got.Labels) != 0 || !got.Workflow.Synced {
		t.Fatal(got, err)
	}
	r.Workflow.ImportID = uuid.NewString()
	if _, err := s.PublishTool(ctx, sc, r, check); !errors.Is(err, domain.ErrInvalid) {
		t.Fatal("reserved ID accepted on update", err)
	}
	if err := s.UnpublishTool(ctx, sc, key); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PublishedTool(ctx, sc.Tenant, key, ""); !errors.Is(err, domain.ErrMissing) {
		t.Fatal(err)
	}
	r.ID, r.Workflow.App = "", app
	want := r.Workflow.ImportID
	r.Workflow.ImportID = "bad"
	if _, err := s.PublishTool(ctx, sc, r, check); !errors.Is(err, domain.ErrInvalid) {
		t.Fatal(err)
	}
	r.Workflow.ImportID = want
	if got, err := s.PublishTool(ctx, sc, r, check); err != nil || got != want {
		t.Fatal(got, err)
	}
	if got, err := s.PublishedTool(ctx, sc.Tenant, want, ""); err != nil || got.ID != want || got.Workflow.App != app {
		t.Fatal(got, err)
	}
}
