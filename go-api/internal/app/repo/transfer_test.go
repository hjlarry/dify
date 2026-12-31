package repo_test

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/app/repo"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestImportTransaction(t *testing.T) {
	s, sc := fixture(t)
	ctx := t.Context()
	doc := domain.Document{App: domain.Metadata{Mode: "workflow", Name: "First"},
		Site:     map[string]any{"title": "Testing", "default_language": "zh-Hans", "custom_disclaimer": "check", "show_workflow_steps": false, "code": "do-not-copy", "app_id": uuid.NewString()},
		Workflow: &domain.WorkflowDocument{Graph: map[string]any{"nodes": []any{map[string]any{"id": "start", "data": map[string]any{"type": "start"}}}, "edges": []any{}, "viewport": map[string]any{"x": 1}}},
	}
	if err := doc.Prepare(domain.ImportOptions{}, sc.Tenant); err != nil {
		t.Fatal(err)
	}
	if _, present := doc.Workflow.Graph["viewport"]; present {
		t.Fatal("retained viewport")
	}
	if _, present := doc.Site["code"]; present {
		t.Fatal("shared site code")
	}
	id, mode, _, err := s.Import(ctx, sc, doc, nil)
	if err != nil || mode != "workflow" || id == "" {
		t.Fatal(id, mode, err)
	}
	sc.App = id
	original, err := s.Export(ctx, sc, "", false)
	if err != nil || original.Site["title"] != "Testing" || original.Site["show_workflow_steps"] != false || original.Workflow == nil {
		t.Fatal(original, err)
	}
	if _, present := original.Site["code"]; present {
		t.Fatal("exposed site access code")
	}
	foreign := sc
	foreign.Tenant = uuid.NewString()
	if _, err := s.Export(ctx, foreign, "", false); !errors.Is(err, domain.ErrMissing) {
		t.Fatal(err)
	}
	if _, _, _, err := s.Import(ctx, foreign, doc, nil); !errors.Is(err, domain.ErrMissing) {
		t.Fatal(err)
	}
	doc.App.Name = "Invalid"
	doc.Site["title"] = "Invalid"
	doc.Workflow.Graph["nodes"] = []any{map[string]any{"id": "start", "data": map[string]any{"type": "start", "icon_type": "image", "icon": uuid.NewString()}}}
	if _, _, _, err := s.Import(ctx, sc, doc, nil); err == nil {
		t.Fatal("accepted unowned file")
	}
	after, err := s.Export(ctx, sc, "", false)
	if err != nil || after.App.Name != "First" || after.Site["title"] != "Testing" {
		t.Fatal(after, err)
	}
	sc.App = ""
	if _, _, _, err := s.Import(ctx, sc, doc, nil); err == nil {
		t.Fatal("created a partial app")
	}
	var apps, sites, drafts int
	if err := s.Pool.QueryRow(ctx, "SELECT (SELECT count(*) FROM apps),(SELECT count(*) FROM sites),(SELECT count(*) FROM workflows)").Scan(&apps, &sites, &drafts); err != nil || apps != 1 || sites != 1 || drafts != 1 {
		t.Fatal(err, apps, sites, drafts)
	}
	sc.App = id
	pgtest.Exec(t, s.Pool, "UPDATE apps SET mode='advanced-chat' WHERE id=$1", id)
	doc.Workflow.Graph["nodes"] = []any{map[string]any{"id": "end", "data": map[string]any{"type": "end"}}}
	if _, _, _, err := s.Import(ctx, sc, doc, nil); err == nil {
		t.Fatal("accepted incompatible overwrite")
	}
}

func TestPendingImportOwnership(t *testing.T) {
	r := miniredis.RunT(t)
	cache := redis.NewClient(&redis.Options{Addr: r.Addr()})
	t.Cleanup(func() { _ = cache.Close() })
	s := repo.Store{Cache: cache, Prefix: "custom"}
	sc := domain.Scope{Tenant: uuid.NewString(), Account: uuid.NewString(), App: uuid.NewString()}
	p := domain.PendingImport{Tenant: sc.Tenant, Account: sc.Account, Content: "app: {name: Example}"}
	ctx := t.Context()
	id := uuid.NewString()
	if err := s.Remember(ctx, id, p); err != nil {
		t.Fatal(err)
	}
	if r.TTL("custom:app_import_info:"+id) != 10*time.Minute {
		t.Fatal(r.Keys())
	}
	for _, other := range []domain.Scope{{Tenant: sc.Tenant, Account: uuid.NewString()}, {Tenant: uuid.NewString(), Account: sc.Account}} {
		if got, err := s.Take(ctx, id, other); err == nil || got.Content != "" {
			t.Fatal("foreign confirmation")
		}
	}
	var ok atomic.Int32
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			if got, err := s.Take(ctx, id, sc); err == nil && got.Content == p.Content {
				ok.Add(1)
			}
		})
	}
	wg.Wait()
	if ok.Load() != 1 {
		t.Fatalf("confirmed %d times", ok.Load())
	}
	if err := s.Remember(ctx, id, p); err != nil {
		t.Fatal(err)
	}
	r.FastForward(10 * time.Minute)
	if _, err := s.Take(ctx, id, sc); err == nil {
		t.Fatal("accepted expired confirmation")
	}
	if err := s.SaveDependencies(ctx, sc, []map[string]any{{"type": "marketplace"}}); err != nil {
		t.Fatal(err)
	}
	if list, err := s.Dependencies(ctx, sc); err != nil || len(list) != 1 {
		t.Fatal(list, err)
	}
	if err := s.SaveDependencies(ctx, sc, nil); err != nil {
		t.Fatal(err)
	}
	if list, err := s.Dependencies(ctx, sc); err != nil || len(list) != 0 {
		t.Fatal(list, err)
	}
}

func TestGuardedImport(t *testing.T) {
	s, sc := fixture(t)
	ctx := t.Context()
	doc := domain.Document{App: domain.Metadata{Mode: "workflow", Name: "First"}, Workflow: &domain.WorkflowDocument{
		Graph: map[string]any{"nodes": []any{map[string]any{"id": "start", "data": map[string]any{"type": "start"}}}, "edges": []any{}},
	}}
	if err := doc.Prepare(domain.ImportOptions{}, sc.Tenant); err != nil {
		t.Fatal(err)
	}
	empty := ""
	if _, _, _, err := s.Import(ctx, sc, doc, &empty); !errors.Is(err, domain.ErrImportStale) {
		t.Fatal(err)
	}
	id, _, _, err := s.Import(ctx, sc, doc, nil)
	if err != nil {
		t.Fatal(err)
	}
	sc.App = id
	original, err := s.Export(ctx, sc, "", false)
	if err != nil {
		t.Fatal(err)
	}
	hash, err := original.Workflow.DraftHash()
	if err != nil {
		t.Fatal(err)
	}

	// Both editors exported the same graph. A feature-only edit still invalidates
	// the other import, including its attempted metadata update.
	type result struct {
		name string
		err  error
	}
	results := make(chan result, 2)
	for _, name := range []string{"A", "B"} {
		go func() {
			next := doc
			next.App.Name = name
			wf := *doc.Workflow
			wf.Features = map[string]any{"opening_statement": name}
			next.Workflow = &wf
			_, _, _, err := s.Import(ctx, sc, next, &hash)
			results <- result{name, err}
		}()
	}
	a, b := <-results, <-results
	if a.err != nil {
		a, b = b, a
	}
	if a.err != nil || !errors.Is(b.err, domain.ErrImportStale) {
		t.Fatalf("first %v, second %v", a, b)
	}
	after, err := s.Export(ctx, sc, "", false)
	if err != nil || after.App.Name != a.name || after.Workflow.Features["opening_statement"] != a.name {
		t.Fatal(after.App.Name, err)
	}
	pgtest.Exec(t, s.Pool, "DELETE FROM workflows WHERE app_id=$1", sc.App)
	if _, _, _, err := s.Import(ctx, sc, doc, &hash); !errors.Is(err, domain.ErrImportStale) {
		t.Fatal(err)
	}
}
