package repo_test

import (
	"errors"
	"slices"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/provider/repo"
)

func TestPluginDefaultsLease(t *testing.T) {
	db := pgtest.Open(t)
	s := repo.Store{Pool: db}
	ctx, tenant := t.Context(), uuid.NewString()
	pgtest.Exec(t, db, "INSERT INTO tenants(id,name) VALUES($1,'new')", tenant)
	pgtest.Exec(t, db, "INSERT INTO go_plugin_defaults(tenant_id,plugin_ids) VALUES($1,ARRAY['acme/llm','acme/tools'])", tenant)
	jobs := make(chan *domain.PluginDefaults, 16)
	var wg sync.WaitGroup
	for range cap(jobs) {
		wg.Go(func() {
			job, err := s.ClaimPluginDefaults(ctx)
			if err != nil {
				t.Error(err)
			} else if job != nil {
				jobs <- job
			}
		})
	}
	wg.Wait()
	if len(jobs) != 1 {
		t.Fatal(len(jobs))
	}
	first := <-jobs
	if first.Attempt != 1 || first.Tenant != tenant || !slices.Equal(first.PluginIDs, []string{"acme/llm", "acme/tools"}) {
		t.Fatal(first)
	}
	ids := []string{"acme/llm:1.0.0@digest"}
	if err := s.PinDefaultPackages(ctx, *first, ids); err != nil {
		t.Fatal(err)
	}
	expire := func() {
		t.Helper()
		pgtest.Exec(t, db, "UPDATE go_plugin_defaults SET available_at=now()-interval '1 second' WHERE tenant_id=$1", tenant)
	}
	expire()
	task := uuid.NewString()
	if err := s.AwaitDefaultInstall(ctx, *first, task); !errors.Is(err, domain.ErrDefaultLease) {
		t.Fatal(err)
	}
	second, err := s.ClaimPluginDefaults(ctx)
	if err != nil || second == nil || second.Attempt != 2 || !slices.Equal(second.Identifiers, ids) {
		t.Fatal(second, err)
	}
	if err = s.PinDefaultPackages(ctx, *second, []string{"new"}); !errors.Is(err, domain.ErrDefaultLease) {
		t.Fatal(err)
	}
	chosen := domain.InitialModel{Type: "llm", Model: "auto", Provider: "acme/llm/text", Automatic: true}
	if err = s.FinishPluginDefaults(ctx, *first, []domain.InitialModel{chosen}, ""); !errors.Is(err, domain.ErrDefaultLease) {
		t.Fatal(err)
	}
	if err = s.AwaitDefaultInstall(ctx, *second, task); err != nil {
		t.Fatal(err)
	}
	if j, err := s.ClaimPluginDefaults(ctx); err != nil || j != nil {
		t.Fatal(j, err)
	}
	expire()
	polled, err := s.ClaimPluginDefaults(ctx)
	if err != nil || polled == nil || polled.Attempt != 1 || polled.Task != task {
		t.Fatal(polled, err)
	}
	if err = s.RetryPluginDefaults(ctx, *polled); err != nil {
		t.Fatal(err)
	}
	expire()
	ready, err := s.ClaimPluginDefaults(ctx)
	if err != nil || ready == nil || ready.Task != task || ready.Attempt != 2 {
		t.Fatal(ready, err)
	}
	pgtest.Exec(t, db, "INSERT INTO tenant_default_models(tenant_id,provider_name,model_type,model_name) VALUES($1,'acme/llm/text','llm','user')", tenant)
	bad := domain.InitialModel{Type: "rerank", Model: "oops", Automatic: true}
	emb := domain.InitialModel{Type: "text-embedding", Model: "embed", Provider: "acme/llm/text"}
	if err = s.FinishPluginDefaults(ctx, *ready, []domain.InitialModel{emb, bad}, ""); !errors.Is(err, domain.ErrInvalid) {
		t.Fatal(err)
	}
	var n int
	if err = db.QueryRow(ctx, "SELECT count(*) FROM tenant_default_models").Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if err = s.FinishPluginDefaults(ctx, *ready, []domain.InitialModel{chosen, emb}, ""); err != nil {
		t.Fatal(err)
	}
	if err = db.QueryRow(ctx, "SELECT count(*) FROM tenant_default_models WHERE tenant_id=$1 AND model_name IN ('user','embed')", tenant).Scan(&n); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	if err = db.QueryRow(ctx, "SELECT count(*) FROM go_plugin_defaults").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}
