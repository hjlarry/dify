package repo_test

import (
	"errors"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestClassicRevisionAtomicity(t *testing.T) {
	s, sc := fixture(t)
	ctx := t.Context()
	app, err := s.Create(ctx, sc, domain.Metadata{Mode: "chat", Name: "Example"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	sc.App = app
	base, err := s.ClassicRevision(ctx, sc)
	if err != nil || base.ID == "" {
		t.Fatal(err, base)
	}
	a, b, outside := uuid.NewString(), uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, s.Pool, `INSERT INTO datasets(id,tenant_id,name,created_by) VALUES($1,$4,'Alpha',$5),($2,$4,'Beta',$5),($3,gen_random_uuid(),'Private',$5)`, a, b, outside, sc.Tenant, sc.Account)
	dataset := func(id string) map[string]any { return map[string]any{"dataset": map[string]any{"id": id}} }
	change := func(id string) domain.ClassicModel {
		return domain.ClassicModel{
			"model": map[string]any{"name": "test-chat", "provider": "demo"}, "pre_prompt": id,
			"agent_mode":      map[string]any{"strategy": "router", "tools": []any{dataset(id)}},
			"dataset_configs": map[string]any{"datasets": map[string]any{"datasets": []any{dataset(id), dataset(outside)}}},
		}
	}
	state := func(want string, count int) {
		t.Helper()
		var saved, link string
		var n int
		err := s.Pool.QueryRow(ctx, `SELECT coalesce(m.pre_prompt,''),(SELECT count(*) FROM app_model_configs q WHERE q.app_id=a.id),
         coalesce((SELECT j.dataset_id::text FROM app_dataset_joins j WHERE j.app_id=a.id),'')
         FROM apps a JOIN app_model_configs m ON a.app_model_config_id=m.id WHERE a.id=$1`, app).Scan(&saved, &n, &link)
		if err != nil || saved != want || n != count || link != want {
			t.Fatal(err, saved, n, link)
		}
	}
	other := sc
	other.Tenant = uuid.NewString()
	if _, err = s.ClassicRevision(ctx, other); !errors.Is(err, domain.ErrConsoleApp) {
		t.Fatal(err)
	}
	if err = s.SaveClassicRevision(ctx, sc, base, change(outside)); err == nil {
		t.Fatal("accepted foreign dataset")
	}
	state("", 1)
	pgtest.Exec(t, s.Pool, `CREATE FUNCTION reject_link() RETURNS trigger AS $$ BEGIN RAISE EXCEPTION 'simulate link error'; END; $$ LANGUAGE plpgsql;
     CREATE TRIGGER reject_link BEFORE INSERT ON app_dataset_joins FOR EACH ROW EXECUTE FUNCTION reject_link()`)
	if err = s.SaveClassicRevision(ctx, sc, base, change(a)); err == nil {
		t.Fatal("missing rollback")
	}
	state("", 1)
	pgtest.Exec(t, s.Pool, "DROP TRIGGER reject_link ON app_dataset_joins")
	var wg sync.WaitGroup
	ids := []string{a, b}
	failures := make([]error, len(ids))
	for i, id := range ids {
		wg.Go(func() { failures[i] = s.SaveClassicRevision(ctx, sc, base, change(id)) })
	}
	wg.Wait()
	var winner, loser string
	for i, err := range failures {
		var conflict *identity.Rejection
		if err == nil {
			winner = ids[i]
		} else if errors.As(err, &conflict) && conflict.Status == 409 {
			loser = ids[i]
		} else {
			t.Fatal(err)
		}
	}
	if winner == "" || loser == "" {
		t.Fatal(failures)
	}
	state(winner, 2)
	base, err = s.ClassicRevision(ctx, sc)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.SaveClassicRevision(ctx, sc, base, change(loser)); err != nil {
		t.Fatal(err)
	}
	state(loser, 3)
	base, err = s.ClassicRevision(ctx, sc)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.SaveClassicRevision(ctx, sc, base, domain.ClassicModel{
		"model": map[string]any{"name": "test-chat"}, "suggested_questions": []any{}, "dataset_configs": map[string]any{}, "retriever_resource": map[string]any{"enabled": false},
	}); err != nil {
		t.Fatal(err)
	}
	state("", 4)
	var sparse bool
	err = s.Pool.QueryRow(ctx, `SELECT m.dataset_configs IS NULL AND m.suggested_questions IS NULL
       AND m.retriever_resource::jsonb='{"enabled":false}'::jsonb
       FROM apps a JOIN app_model_configs m ON a.app_model_config_id=m.id WHERE a.id=$1`, app).Scan(&sparse)
	if err != nil || !sparse {
		t.Fatal("empty settings must be NULL and explicit false retained", err)
	}
}
