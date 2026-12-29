package repo_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestReleaseSnapshot(t *testing.T) {
	ctx := t.Context()
	s, sc := fixture(t)
	var err error
	sc.App, err = s.Create(ctx, sc, domain.Metadata{Mode: "workflow", Name: "release"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.ReleaseSnapshot(ctx, sc); !errors.Is(err, domain.ErrNoDraft) {
		t.Fatal(err)
	}
	const graph = `{"nodes":[{"id":"s","data":{"type":"start","selected":true}}],"edges":[]}`
	draft, err := s.SaveDraft(ctx, sc, domain.Draft{Graph: json.RawMessage(graph), Features: json.RawMessage("{}")})
	if err != nil {
		t.Fatal(err)
	}
	exec := func(query string, args ...any) { t.Helper(); pgtest.Exec(t, s.Pool, query, args...) }
	exec("UPDATE apps SET enable_api=true,enable_site=false WHERE id=$1", sc.App)
	check := func(tested, published bool) {
		t.Helper()
		snap, err := s.ReleaseSnapshot(ctx, sc)
		if err != nil || snap.Draft == nil || snap.Mode != "workflow" || !snap.ServiceAPI || snap.WebApp || snap.Tested != tested || (snap.Published != nil) != published {
			t.Fatal(snap, err)
		}
	}
	check(false, false)
	if _, err := s.Publish(ctx, sc, domain.Mark{}, domain.PublishPolicy{}); err != nil {
		t.Fatal(err)
	}
	check(false, true)
	exec("UPDATE workflows SET updated_at='2020-01-01 01:01:01.000001' WHERE id=$1", draft.ID)
	test := func(tenant, from, status, g string, offset int) {
		t.Helper()
		exec(`INSERT INTO workflow_runs(tenant_id,app_id,workflow_id,type,triggered_from,version,status,graph,created_by_role,created_by,created_at)
   VALUES($1,$2,$3,'workflow',$4,'draft',$5,$6,'account',$7,'2020-01-01 01:01:01'::timestamp+$8::int * interval '1 microsecond')`, tenant, sc.App, draft.ID, from, status, g, sc.Account, offset)
	}
	test(sc.Tenant, "debugging", "succeeded", graph, 0)
	check(false, true)
	test(sc.Tenant, "debugging", "succeeded", `{"nodes":[{"id":"s","position":{"x":99},"data":{"type":"start","variables":[]}}]}`, 1)
	test(sc.Tenant, "app-run", "failed", graph, 50)
	test(uuid.NewString(), "debugging", "failed", graph, 60)
	check(true, true)
	test(sc.Tenant, "debugging", "failed", graph, 2)
	check(false, true)
	test(sc.Tenant, "debugging", "succeeded", `{"nodes":[]}`, 3)
	check(false, true)
	test(sc.Tenant, "debugging", "succeeded", graph, 4)
	check(true, true)
	exec("UPDATE workflows SET updated_at=clock_timestamp(),features='{\"changed\":true}' WHERE id=$1", draft.ID)
	check(false, true)
	snap, err := s.ReleaseSnapshot(ctx, sc)
	if err != nil || !snap.Draft.ChangesSince(snap.Published).FeaturesChanged {
		t.Fatal(snap, err)
	}
	sc.Tenant = uuid.NewString()
	if _, err := s.ReleaseSnapshot(ctx, sc); !errors.Is(err, domain.ErrNoDraft) {
		t.Fatal("foreign app", err)
	}
}
