package repo_test

import (
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/app/repo"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func fixture(t *testing.T) (*repo.Store, domain.Scope) {
	t.Helper()
	pool := pgtest.Open(t)
	scope := domain.Scope{Tenant: uuid.NewString(), Account: uuid.NewString()}
	pgtest.Exec(t, pool, "INSERT INTO tenants(id,name) VALUES ($1,'workspace')", scope.Tenant)
	pgtest.Exec(t, pool, `INSERT INTO accounts(id,name,email,interface_language) VALUES ($1,'Author','author@example.test','zh-Hans')`, scope.Account)
	pgtest.Exec(t, pool, `INSERT INTO tenant_account_joins(account_id,tenant_id,role,current) VALUES($1,$2,'owner',true)`, scope.Account, scope.Tenant)
	return &repo.Store{Pool: pool}, scope
}

func TestApplicationAtomicCreationAndKeyLimits(t *testing.T) {
	s, sc := fixture(t)
	ctx := t.Context()
	count := func(query string, want int) {
		t.Helper()
		var n int
		if err := s.Pool.QueryRow(ctx, query).Scan(&n); err != nil || n != want {
			t.Fatalf("%s: %d, want %d, %v", query, n, want, err)
		}
	}
	app := domain.Metadata{Mode: "chat", Name: "Hello_%"}
	outsider := domain.Scope{Tenant: sc.Tenant, Account: uuid.NewString()}
	if _, err := s.Create(ctx, outsider, app, nil); !errors.Is(err, domain.ErrForbidden) {
		t.Fatal(err)
	}
	count("SELECT count(*) FROM apps", 0)
	pgtest.Exec(t, s.Pool, `INSERT INTO tenant_default_models(tenant_id,provider_name,model_name,model_type) VALUES($1,'p','demo','llm')`, sc.Tenant)
	id, err := s.Create(ctx, sc, app, nil)
	if err != nil {
		t.Fatal(err)
	}
	sc.App = id
	opts := domain.Filter{Page: 1, Limit: 20, Mode: "all", Search: "_%"}
	page, err := s.Read(ctx, sc, opts)
	if err != nil || page.Total != 1 {
		t.Fatal(err, page)
	}
	item := page.Data[0]
	site := item["site"].(domain.View)
	if site["default_language"] != "zh-Hans" || len(site["code"].(string)) != 16 || site["code"] != site["access_token"] || item["model_config"].(domain.View)["model"].(map[string]any)["name"] != "demo" {
		t.Fatal(item)
	}
	if err := s.Star(ctx, sc, true); err != nil {
		t.Fatal(err)
	}
	if err := s.Star(ctx, sc, true); err != nil {
		t.Fatal(err)
	}
	opts.Starred = true
	listScope := sc
	listScope.App = ""
	page, err = s.Read(ctx, listScope, opts)
	if err != nil || len(page.Data) != 1 || page.Data[0]["is_starred"] != true {
		t.Fatal(err, page)
	}
	outside := sc
	outside.Tenant = uuid.NewString()
	if _, err := s.Read(ctx, outside, opts); !errors.Is(err, domain.ErrMissing) {
		t.Fatal(err)
	}
	if _, err := s.CreateKey(ctx, outside); !errors.Is(err, domain.ErrMissing) {
		t.Fatal(err)
	}
	if err := s.Remove(ctx, outside); !errors.Is(err, domain.ErrMissing) {
		t.Fatal(err)
	}
	wrongIcon, kind := uuid.NewString(), "image"
	if err := s.Update(ctx, sc, domain.Patch{UpdateIcon: true, IconType: &kind, Icon: &wrongIcon}); !errors.Is(err, domain.ErrIcon) {
		t.Fatal(err)
	}
	pgtest.Exec(t, s.Pool, `INSERT INTO api_tokens(app_id,tenant_id,token,type) VALUES($1,NULL,'app-legacy','app'),($1,$2,'app-foreign','app')`, id, outside.Tenant)
	var wg sync.WaitGroup
	var created atomic.Int32
	for range 21 {
		wg.Go(func() {
			key, err := s.CreateKey(ctx, sc)
			if errors.Is(err, domain.ErrMaxKeys) {
				return
			}
			if err != nil || !strings.HasPrefix(key.Token, "app-") || len(key.Token) != 28 {
				t.Error("key contract", err)
				return
			}
			created.Add(1)
		})
	}
	wg.Wait()
	keys, err := s.Keys(ctx, sc)
	if err != nil || len(keys) != 10 || created.Load() != 9 {
		t.Fatal(err, len(keys), created.Load())
	}
	for _, key := range keys {
		if key.Token == "app-foreign" {
			t.Fatal("cross-tenant token")
		}
		if key.Token == "app-legacy" {
			if err := s.DeleteKey(ctx, sc, key.ID); err != nil {
				t.Fatal(err)
			}
			if err := s.DeleteKey(ctx, sc, key.ID); !errors.Is(err, domain.ErrKeyMissing) {
				t.Fatal(err)
			}
		}
	}
	count("SELECT count(*) FROM api_tokens", 10)
	if err := s.Remove(ctx, sc); err != nil {
		t.Fatal(err)
	}
	count("SELECT count(*) FROM apps", 0)
	count("SELECT count(*) FROM sites", 0)
	count("SELECT count(*) FROM app_stars", 0)
	count("SELECT count(*) FROM api_tokens", 1)
}

func TestAtomicStarterDraft(t *testing.T) {
	s, sc := fixture(t)
	ctx := t.Context()
	for mode, token := range map[string]string{
		"workflow":      "9a06ff1eced10cce1726f70efc8bbb08e7e61fc927fcfadadd4c69b4c5bca75f",
		"advanced-chat": "fb317065e71e551a6d949e1132a3062ca1bc678003aed4a3f31894d5065f7bf7",
	} {
		draft, err := domain.StarterDraft(mode)
		if err != nil {
			t.Fatal(err)
		}
		app := domain.Metadata{Mode: mode, Name: "First"}
		bad := *draft
		bad.Graph = []byte("[]")
		if _, err := s.Create(ctx, sc, app, &bad); err == nil {
			t.Fatal("invalid starter was persisted")
		}
		target := sc
		target.App, err = s.Create(ctx, sc, app, draft)
		if err != nil {
			t.Fatal(err)
		}
		doc, err := s.Export(ctx, target, "", false)
		if err != nil {
			t.Fatal(err)
		}
		// Reference tokens from services.workflow.graph_diff.draft_token.
		if hash, err := doc.Workflow.DraftHash(); err != nil || hash != token {
			t.Fatal(mode, hash, err)
		}
	}
	var apps, sites, drafts int
	if err := s.Pool.QueryRow(ctx, "SELECT (SELECT count(*) FROM apps),(SELECT count(*) FROM sites),(SELECT count(*) FROM workflows)").Scan(&apps, &sites, &drafts); err != nil || apps != 2 || sites != 2 || drafts != 2 {
		t.Fatal(apps, sites, drafts, err)
	}
}

func TestSiteRepairRollsBackOneApp(t *testing.T) {
	s, sc := fixture(t)
	pgtest.Exec(t, s.Pool, `INSERT INTO apps(id,tenant_id,name,mode,enable_site,enable_api)
 VALUES('10000000-0000-4000-8000-000000000001',$1,'First','chat',true,true),
 ('20000000-0000-4000-8000-000000000002',$1,'Second','workflow',true,true)`, sc.Tenant)
	pgtest.Exec(t, s.Pool, "ALTER TABLE sites ADD CONSTRAINT fail_first CHECK(title<>'First')")
	stats, err := s.RepairSites(t.Context())
	if err == nil || stats.Failed != 1 || stats.Created != 1 {
		t.Fatal(stats, err)
	}
	var name string
	if err = s.Pool.QueryRow(t.Context(), "SELECT title FROM sites").Scan(&name); err != nil || name != "Second" {
		t.Fatal(name, err)
	}
	pgtest.Exec(t, s.Pool, "ALTER TABLE sites DROP CONSTRAINT fail_first")
	stats, err = s.RepairSites(t.Context())
	if err != nil || stats.Failed != 0 || stats.Created != 1 {
		t.Fatal(stats, err)
	}
}
