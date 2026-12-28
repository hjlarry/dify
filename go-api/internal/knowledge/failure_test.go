package knowledge_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestRetryIndexPublication(t *testing.T) {
	t.Setenv("VECTOR_STORE", "qdrant")
	c := setup(t)
	ctx, key := t.Context(), c.key()
	ds := c.highQuality(key, "retry")
	db := c.Storage.PG
	store := c.svc.Store
	v := c.vectors()
	doc := c.createText(key, ds, "test", "material", nil)
	c.ingest()
	stale := c.claim("refresh")
	c.expire(stale)
	j := c.claim("refresh")
	if e := store.FailJob(ctx, stale, "expired"); !errors.Is(e, domain.ErrLease) {
		t.Fatal(e)
	}
	if d := c.readSource(j); d.Status != "indexing" {
		t.Fatal(d)
	}
	if e := store.FailJob(ctx, j, "model unavailable"); e != nil {
		t.Fatal(e)
	}
	if d := c.readSource(j); d.Status != "error" {
		t.Fatal(d)
	}
	pgtest.Exec(t, db, `UPDATE go_knowledge_jobs SET completed_at=now()-interval '1 day' WHERE id=$1`, j.ID)
	if e := store.ExpireReports(ctx); e != nil {
		t.Fatal(e)
	}
	editor := uuid.NewString()
	pgtest.Exec(t, db, `INSERT INTO accounts(id,name,email,status) VALUES ($1,'Editor','other@example.test','active')`, editor)
	pgtest.Exec(t, db, `INSERT INTO tenant_account_joins(tenant_id,account_id,role) VALUES ($1,$2,'editor')`, c.Tenant, editor)
	a := domain.Scope{Tenant: c.Tenant, Dataset: ds, Account: editor, Role: "editor"}
	retry := func() error {
		return store.ChangeDocuments(ctx, a, domain.DocumentAction{IDs: []string{doc}, Action: "retry"})
	}
	pgtest.Exec(t, db, `UPDATE datasets SET permission='only_me' WHERE id=$1`, ds)
	if e := retry(); !errors.Is(e, domain.ErrForbidden) {
		t.Fatal(e)
	}
	pgtest.Exec(t, db, `UPDATE datasets SET permission='all_team_members' WHERE id=$1`, ds)
	if e := retry(); e != nil {
		t.Fatal(e)
	}
	resumed := c.refresh()
	if resumed.Details["actor"] != editor || resumed.Details["credential_id"] != nil || resumed.Details["initial"] != true || len(v.rows) != 1 {
		t.Fatal(resumed, v.rows)
	}
	id := c.expectText(key, ds, "material", "material")
	c.call(key, "POST", "/"+ds+"/documents/"+doc+"/segments/"+id, object{"segment": object{"content": "edited"}}, 200)
	edit := c.claim("refresh")
	if e := store.FailJob(ctx, edit, "publish failed"); e != nil {
		t.Fatal(e)
	}
	c.JSON("POST", "datasets/"+ds+"/retry", object{"document_ids": []string{doc}}, 204)
	resumed = c.refresh()
	if resumed.Details["rebuild"] != true || c.expectText(key, ds, "edited", "edited") != id {
		t.Fatal(resumed)
	}
	c.call(key, "POST", "/"+ds+"/documents/"+doc+"/segments/"+id, object{"segment": object{"content": "changed"}}, 200)
	if e := store.FailJob(ctx, c.claim("refresh"), "publish failed"); e != nil {
		t.Fatal(e)
	}
	c.call(key, "DELETE", "/"+ds+"/documents/"+doc, nil, 204)
	for range 2 {
		if e := c.svc.Refresh(ctx, c.claim("purge")); e != nil {
			t.Fatal(e)
		}
	}
	if len(v.rows) != 0 {
		t.Fatal("stale points", v.rows)
	}
}
