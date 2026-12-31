package repo_test

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/repo"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestLegacyJinaCredential(t *testing.T) {
	db := pgtest.Open(t)
	store := repo.Store{Pool: db}
	scope := domain.Scope{Tenant: uuid.NewString()}
	p, err := domain.LookupSource("jinareader")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ plugin, provider, kind, raw, old, key string }{
		{p.Plugin, p.Name, "api-key", `{"integration_secret":"old"}`, "", "old"},
		{p.Plugin, p.Name, "api-key", `{"api_key":"new","integration_secret":"old"}`, "", "new"},
		{p.Plugin, p.Name, "api-key", `{"api_key":"new"}`, "", "new"},
		{p.Plugin, p.Name, "oauth2", `{"integration_secret":"old"}`, "old", ""},
		{"other/jina_datasource", p.Name, "api-key", `{"integration_secret":"old"}`, "old", ""},
		{p.Plugin, "another", "api-key", `{"integration_secret":"old"}`, "old", ""},
	} {
		id := uuid.NewString()
		pgtest.Exec(t, db, `INSERT INTO datasource_providers(id,tenant_id,name,plugin_id,provider,auth_type,encrypted_credentials)
 VALUES($1,$2,$3,$4,$5,$6,$7)`, id, scope.Tenant, id, tc.plugin, tc.provider, tc.kind, tc.raw)
		v, err := store.SourceCredential(t.Context(), scope, domain.SourceProvider{Plugin: tc.plugin, Name: tc.provider}, id, false)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]string
		if json.Unmarshal([]byte(v.Sealed), &fields) != nil || len(fields) != 1 || fields["api_key"] != tc.key || fields["integration_secret"] != tc.old {
			t.Fatalf("unexpected credential fields for %s %s", tc.plugin, tc.kind)
		}
		var same bool
		if err = db.QueryRow(t.Context(), `SELECT encrypted_credentials=$2::jsonb FROM datasource_providers WHERE id=$1`, id, tc.raw).Scan(&same); err != nil || !same {
			t.Fatal("credential changed during read", err)
		}
	}
}

func TestSourceMigrationSnapshot(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Open(t)
	store := repo.Store{Pool: db}
	tenant := uuid.NewString()
	pgtest.Exec(t, db, `INSERT INTO tenants(id,name,encrypt_public_key) VALUES($1,'A','public')`, tenant)
	pgtest.Exec(t, db, `INSERT INTO data_source_oauth_bindings(tenant_id,provider,access_token,source_info) VALUES($1,'notion','before','{}')`, tenant)
	p, err := domain.LookupSource("notion_datasource")
	if err != nil {
		t.Fatal(err)
	}
	avatar := "default"
	rows := []domain.SourceCredential{{ID: uuid.NewString(), Name: "Auth 1", Avatar: &avatar, Sealed: "{}", AuthType: "oauth2"}}
	for _, statement := range []string{
		"UPDATE data_source_oauth_bindings SET access_token='changed' WHERE tenant_id=$1",
		"UPDATE tenants SET encrypt_public_key='rotated' WHERE id=$1",
	} {
		before, err := store.SourceSnapshot(ctx, tenant, p)
		if err != nil {
			t.Fatal(err)
		}
		pgtest.Exec(t, db, statement, tenant)
		if err = store.MigrateSources(ctx, tenant, p, before, rows); err != domain.ErrSourceCredential {
			t.Fatal("stale snapshot accepted", err)
		}
	}
	before, err := store.SourceSnapshot(ctx, tenant, p)
	if err != nil {
		t.Fatal(err)
	}
	duplicate := rows[0]
	duplicate.ID = uuid.NewString()
	if err = store.MigrateSources(ctx, tenant, p, before, append(rows, duplicate)); err == nil {
		t.Fatal("duplicate name accepted")
	}
	if err = store.MigrateSources(ctx, tenant, p, before, rows); err != nil {
		t.Fatal("failed insert left partial group", err)
	}
}

func TestSourceMigrationPages(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Open(t)
	store := repo.Store{Pool: db}
	pgtest.Exec(t, db, `INSERT INTO tenants(name) SELECT 'source-'||i FROM generate_series(1,302) i`)
	pgtest.Exec(t, db, `INSERT INTO data_source_api_key_auth_bindings(tenant_id,category,provider)
 SELECT t.id,'website',v.p FROM tenants t CROSS JOIN (VALUES('firecrawl'),('firecrawl'),('jinareader')) v(p)
 WHERE t.name LIKE 'source-%'`)
	pgtest.Exec(t, db, `INSERT INTO data_source_oauth_bindings(tenant_id,provider,access_token,source_info)
 SELECT t.id,'notion','test','{}' FROM tenants t WHERE t.name LIKE 'source-%' AND t.id<>(SELECT min(id::text)::uuid FROM tenants WHERE name LIKE 'source-%')`)
	after := domain.SourceMigrationTarget{Tenant: uuid.Nil.String()}
	seen := map[domain.SourceMigrationTarget]bool{}
	for {
		batch, err := store.SourceTargets(ctx, after)
		if err != nil {
			t.Fatal(err)
		}
		if len(batch) == 0 {
			break
		}
		for _, r := range batch {
			if seen[r] {
				t.Fatal("duplicate group")
			}
			seen[r] = true
			after = r
		}
	}
	if len(seen) != 905 {
		t.Fatal(len(seen))
	}
}
