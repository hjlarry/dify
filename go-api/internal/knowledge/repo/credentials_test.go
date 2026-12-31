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
