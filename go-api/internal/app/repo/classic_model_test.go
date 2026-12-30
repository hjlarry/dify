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

func TestClassicConversionTransaction(t *testing.T) {
	s, sc := fixture(t)
	ctx := t.Context()
	icon, bg := "🎛", "#E4F0FF"
	id, err := s.Create(ctx, sc, domain.Metadata{Mode: "chat", Name: "Source", Icon: &icon, IconBackground: &bg}, nil)
	if err != nil {
		t.Fatal(err)
	}
	sc.App = id
	pgtest.Exec(t, s.Pool, `UPDATE apps SET enable_site=false, api_rpm=11,api_rph=30,is_public=true WHERE id=$1`, id)
	pgtest.Exec(t, s.Pool, `INSERT INTO api_tokens(app_id,type,token,tenant_id) VALUES($1,'app','source-key',$2)`, id, sc.Tenant)
	pgtest.Exec(t, s.Pool, `UPDATE app_model_configs SET pre_prompt='Hello' WHERE app_id=$1`, id)
	before, err := s.ClassicRevision(ctx, sc)
	if err != nil {
		t.Fatal(err)
	}
	empty := ""
	options := domain.ChatConversion{Name: &empty, Icon: &empty, IconType: &empty, IconBackground: &empty}
	foreign := sc
	foreign.Tenant = uuid.NewString()
	if _, err = s.ConvertChat(ctx, foreign, options); err == nil {
		t.Fatal("cross-tenant conversion")
	}
	image, fake := "image", uuid.NewString()
	if _, err = s.ConvertChat(ctx, sc, domain.ChatConversion{IconType: &image, Icon: &fake}); !errors.Is(err, domain.ErrIcon) {
		t.Fatal("unowned image", err)
	}
	pgtest.Exec(t, s.Pool, `CREATE FUNCTION deny_conversion() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN RAISE EXCEPTION 'draft unavailable'; END; $$;
 CREATE TRIGGER deny_conversion BEFORE INSERT ON workflows FOR EACH ROW EXECUTE FUNCTION deny_conversion()`)
	if out, e := s.ConvertChat(ctx, sc, options); e == nil || out.ID != "" {
		t.Fatal("draft failure committed", out, e)
	}
	var reverted bool
	err = s.Pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM apps)=1 AND (SELECT count(*) FROM sites)=1
  AND NOT EXISTS(SELECT 1 FROM workflows)`).Scan(&reverted)
	if err != nil || !reverted {
		t.Fatal("conversion left partial state", err)
	}
	pgtest.Exec(t, s.Pool, "DROP TRIGGER deny_conversion ON workflows")
	out, err := s.ConvertChat(ctx, sc, options)
	if err != nil || out.ID == "" || out.ID == id || out.SiteEnabled || !out.APIEnabled {
		t.Fatal(out, err)
	}
	var correct bool
	err = s.Pool.QueryRow(ctx, `SELECT a.mode='advanced-chat' AND a.name='Source(workflow)' AND a.icon=$2
 AND a.icon_background=$3 AND a.enable_site=false AND a.enable_api AND a.api_rpm=11 AND a.api_rph=30 AND a.is_public
 AND a.app_model_config_id IS NULL AND a.workflow_id IS NULL AND w.version='draft' AND w.created_by=a.created_by
 AND w.graph::jsonb #>> '{nodes,2,id}'='answer'
 AND NOT EXISTS(SELECT FROM api_tokens WHERE app_id=a.id)
 FROM apps a JOIN sites s ON a.id=s.app_id JOIN workflows w ON w.app_id=a.id WHERE a.id=$1`, out.ID, icon, bg).Scan(&correct)
	if err != nil || !correct {
		t.Fatal("converted app settings", out.ID, err)
	}
	target := sc
	target.App = out.ID
	if _, err = s.ConvertChat(ctx, target, options); !errors.Is(err, domain.ErrConsoleApp) {
		t.Fatal("re-conversion", err)
	}
	after, err := s.ClassicRevision(ctx, sc)
	if err != nil || after.ID != before.ID {
		t.Fatal("source revision changed", err)
	}
	err = s.Pool.QueryRow(ctx, `SELECT NOT EXISTS(SELECT FROM workflows WHERE app_id=$1)
 AND EXISTS(SELECT FROM api_tokens WHERE app_id=$1 AND token='source-key')
 AND EXISTS(SELECT FROM app_model_configs WHERE app_id=$1 AND pre_prompt='Hello')`, id).Scan(&correct)
	if err != nil || !correct {
		t.Fatal("source app overwritten", err)
	}
}
