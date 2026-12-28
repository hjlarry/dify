package knowledge_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

func TestWebsiteSourceIdentity(t *testing.T) {
	// Generated with 1.21.1 WebsiteCrawlProvider.instance_id,
	// _receipt_key and _start_marker_key.
	for name, instance := range map[string]string{
		"firecrawl":  "bd0ac683a5d3a926eb9c2f216ea54081970e6c9cf4d29814d296e87298dcbfe5",
		"watercrawl": "bd3c223aca41c0eec303e124293c7494a616e41a574beb3c5a76656067090f66",
		"jinareader": "b1f29bbf5f0f7bb49859bf04c53bdda5d53d0d17624c79c2f20f20c9f89785cb",
	} {
		p, err := domain.LookupSource(name)
		if err != nil {
			t.Fatal(err)
		}
		a, err := p.Website(object{"base_url": " HTTPS://Site.EXAMPLE:443/aB/// "})
		if err != nil || a.Instance != instance {
			t.Fatalf("%s instance=%s err=%v", name, a.Instance, err)
		}
	}
	p, _ := domain.LookupSource("firecrawl")
	a, err := p.Website(nil)
	if err != nil {
		t.Fatal(err)
	}
	const tenant = "166ad18e-30ab-479a-902a-6826bbbeb650"
	const digest = "4383a98254042165e27ea11c91de9b8a256f3ebde4746d240267a6d59a34101f"
	const instance = "ce9f1d3a249cf1516fed4c4f9d2849f4c11faf1bccfea1b8080d53fecc2e4797"
	r, err := a.Reference(tenant, "j-128_1")
	if err != nil || r.StorageKey() != "website_files/"+tenant+"/firecrawl/"+instance+"/"+digest || r.TimerKey() != "website_crawl:"+tenant+":firecrawl:"+instance+":"+digest {
		t.Fatal(r, err)
	}
	for _, job := range []string{"", "a/..", "?other", "%2F", "."} {
		if _, err := a.Reference(tenant, job); err == nil {
			t.Fatal(job)
		}
	}
	for _, v := range []any{true, 23, "https://me:pass@site", "http://site?p", "https://site:98766", " "} {
		if _, err := p.Website(object{"base_url": v}); err == nil {
			t.Fatal(v)
		}
	}
}

type sourceVault struct{ provider.Vault }

func (sourceVault) Decrypt(ctx context.Context, tenant, raw string, fields []string) (provider.Credentials, error) {
	return provider.ParseCredentials(raw)
}

func (c *fixture) addSourceCredential(name, owner, visibility, raw string, preferred bool) string {
	p, err := domain.LookupSource(name)
	if err != nil {
		c.T.Fatal(err)
	}
	id := uuid.NewString()
	pgtest.Exec(c.T, c.Storage.PG, `INSERT INTO datasource_providers(id,tenant_id,name,provider,plugin_id,auth_type,encrypted_credentials,user_id,is_default,expires_at,visibility) VALUES($1,$2,$3,$4,$5,'api-key',$6,nullif($7::text,'')::uuid,$8,-1,$9)`, id, c.Tenant, "test "+id, name, p.Plugin, raw, owner, preferred, visibility)
	return id
}

func TestSourceCredentialVisibility(t *testing.T) {
	c := setup(t)
	p, _ := domain.LookupSource("notion_datasource")
	a := domain.Scope{Tenant: c.Tenant, Account: c.Account, Role: "owner"}
	owner := uuid.NewString()
	team := c.addSourceCredential(p.Name, "", "all_team_members", "{}", false)
	private := c.addSourceCredential(p.Name, owner, "only_me", "{}", true)
	shared := c.addSourceCredential(p.Name, owner, "partial_members", "{}", false)
	check := func(actor domain.Scope, id string, stored bool, want string) {
		t.Helper()
		got, err := c.svc.Store.SourceCredential(t.Context(), actor, p, id, stored)
		if got.ID != want || want == "" && !errors.Is(err, domain.ErrSourceCredential) || want != "" && err != nil {
			t.Fatalf("selected %q got %q, want %q: %v", id, got.ID, want, err)
		}
	}
	check(a, "", false, team)
	check(a, private, false, "")
	check(a, private, true, private)
	check(a, shared, false, "")
	for _, kind := range []string{"builtin_tool_provider", "datasource_provider"} {
		pgtest.Exec(t, c.Storage.PG, `INSERT INTO credential_permissions(credential_id,credential_type,account_id,tenant_id) VALUES($1,$2,$3,$4)`, shared, kind, c.Account, c.Tenant)
		check(a, shared, false, map[string]string{"datasource_provider": shared}[kind])
	}
	check(domain.Scope{Tenant: uuid.NewString(), Account: owner}, private, true, "")
	check(domain.Scope{Tenant: c.Tenant, Account: owner}, "", false, private)
	pgtest.Exec(t, c.Storage.PG, "DELETE FROM datasource_providers WHERE id=$1", private)
	check(a, private, true, "")
	check(a, "invalid", false, "")
	c.svc.Vault = sourceVault{}
	c.addSourceCredential("firecrawl", "", "all_team_members", `{"base_url":"https://abc.test/api","firecrawl_api_key":"key"}`, true)
	web, err := c.svc.WebAccess(t.Context(), a, "firecrawl")
	if err != nil || web.Key != "key" || web.Base != "https://abc.test/api" {
		t.Fatal(err)
	}
}

func TestAtomicSourceEdits(t *testing.T) {
	c := setup(t)
	a := domain.Scope{Tenant: c.Tenant, Account: c.Account}
	ctx := t.Context()
	p, _ := domain.LookupSource("firecrawl")
	store := c.svc.Store
	cred := domain.SourceCredential{Sealed: "{}", AuthType: "api-key", Visibility: "all_team_members", Expires: -1}
	add := domain.SourceEdit{Action: "create", Credential: cred}
	errs := make(chan error, 4)
	for range 4 {
		go func() { errs <- store.EditSource(ctx, a, p, add) }()
	}
	for range 4 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	rows, err := store.VisibleSources(ctx, a, p)
	if err != nil || len(rows) != 4 {
		t.Fatal(len(rows), err)
	}
	names := map[string]bool{}
	for _, r := range rows {
		names[r.Name] = true
	}
	if !names["API KEY 1"] || !names["API KEY 4"] {
		t.Fatal(names)
	}
	change := func(action string, e domain.SourceCredential, expected *domain.SourceCredential) error {
		return store.EditSource(ctx, a, p, domain.SourceEdit{Action: action, Credential: e, Expected: expected})
	}
	if err = change("default", rows[1], nil); err != nil {
		t.Fatal(err)
	}
	stale := rows[1]
	if err = change("update", rows[1], &stale); !errors.Is(err, domain.ErrSourceChanged) {
		t.Fatal(err)
	}
	preferred, err := store.SourceCredential(ctx, a, p, "", true)
	if err != nil || !preferred.Default || preferred.ID != stale.ID {
		t.Fatal(err)
	}
	next := preferred
	next.Name, next.Sealed = "new", `{"v":1}`
	if err = change("update", next, &preferred); err != nil {
		t.Fatal(err)
	}
	if err = change("update", next, &preferred); !errors.Is(err, domain.ErrSourceChanged) {
		t.Fatal(err)
	}
	if err = change("update-name", domain.SourceCredential{ID: rows[0].ID, Name: "new"}, nil); !errors.Is(err, domain.ErrSourceName) {
		t.Fatal(err)
	}
	private := c.addSourceCredential("firecrawl", c.Account, "only_me", "{}", false)
	if err = change("default", domain.SourceCredential{ID: private}, nil); err == nil {
		t.Fatal("private default")
	}
	if err = change("delete", next, nil); err != nil {
		t.Fatal(err)
	}
	if _, err = store.SourceCredential(ctx, a, p, next.ID, false); !errors.Is(err, domain.ErrSourceCredential) {
		t.Fatal(err)
	}
}

func TestSourceClientCAS(t *testing.T) {
	c := setup(t)
	a := domain.Scope{Tenant: c.Tenant, Account: c.Account}
	ctx := t.Context()
	p, _ := domain.LookupSource("notion_datasource")
	pgtest.Exec(t, c.Storage.PG, `INSERT INTO datasource_oauth_params(id,plugin_id,provider,system_credentials) VALUES(gen_random_uuid(),$1,$2,'{"k":"v"}')`, p.Plugin, p.Name)
	store := c.svc.Store
	before, err := store.SourceClient(ctx, a.Tenant, p)
	if err != nil || before.System == "" || before.Sealed != "" {
		t.Fatal(err)
	}
	next := domain.SourceClient{Sealed: `{"client":"custom"}`, Enabled: true}
	if err := store.SetSourceClient(ctx, a, p, before, next); err != nil {
		t.Fatal(err)
	}
	if err = store.SetSourceClient(ctx, a, p, before, next); !errors.Is(err, domain.ErrSourceChanged) {
		t.Fatal("stale replacement", err)
	}
	fresh, err := store.SourceClient(ctx, a.Tenant, p)
	if err != nil || !fresh.Enabled || fresh.Sealed == "" {
		t.Fatal(err)
	}
	other, err := store.SourceClient(ctx, uuid.NewString(), p)
	if err != nil || other.Sealed != "" || other.System == "" {
		t.Fatal(err)
	}
	next.Enabled = false
	if err = store.SetSourceClient(ctx, a, p, fresh, next); err != nil {
		t.Fatal(err)
	}
	after, err := store.SourceClient(ctx, a.Tenant, p)
	if err != nil || after.Enabled || after.Sealed != fresh.Sealed {
		t.Fatal(err)
	}
	if err = store.SetSourceClient(ctx, a, p, after, domain.SourceClient{}); err != nil {
		t.Fatal(err)
	}
	if err = store.SetSourceClient(ctx, a, p, after, next); !errors.Is(err, domain.ErrSourceChanged) {
		t.Fatal("resurrected", err)
	}
}
