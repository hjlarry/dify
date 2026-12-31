package repo_test

import (
	"errors"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/provider/repo"
)

func TestPluginCredentialRemoval(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Open(t)
	cache := redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
	t.Cleanup(func() { _ = cache.Close() })
	store := repo.Store{Pool: db, Cache: cache, Prefix: "test"}
	tenant, other := uuid.NewString(), uuid.NewString()
	const plugin = "vendor/fine_tune"
	const name = plugin + "/demo"
	seed := func(workspace, provider string) string {
		credential, binding := uuid.NewString(), uuid.NewString()
		pgtest.Exec(t, db, `INSERT INTO provider_credentials(id,tenant_id,provider_name,credential_name,encrypted_config)
            VALUES($1,$2,$3,'Active','opaque'),(gen_random_uuid(),$2,$3,'Inactive','opaque')`, credential, workspace, provider)
		pgtest.Exec(t, db, `INSERT INTO providers(id,tenant_id,provider_name,credential_id,is_valid) VALUES($1,$2,$3,$4,true)`, binding, workspace, provider, credential)
		pgtest.Exec(t, db, `INSERT INTO tenant_preferred_model_providers(tenant_id,provider_name,preferred_provider_type)VALUES($1,$2,'custom')`, workspace, provider)
		key := "test:provider_credentials:v2:tenant_id:" + workspace + ":id:" + binding
		if err := cache.Set(ctx, key, "old", time.Minute).Err(); err != nil {
			t.Fatal(err)
		}
		return key
	}
	target := seed(tenant, name)
	wildcard := seed(tenant, "vendor/fineXtune/demo")
	suffix := seed(tenant, "vendor/fine_tune_alt/demo")
	foreign := seed(other, name)
	pgtest.Exec(t, db, `INSERT INTO provider_model_credentials(tenant_id,provider_name,model_name,model_type,credential_name,encrypted_config)
        VALUES($1,$2,'custom','llm','one','model')`, tenant, name)
	for _, bad := range []string{"", "vendor/%", "vendor/fine_tune/demo"} {
		if err := store.RemovePluginCredentials(ctx, tenant, bad); !errors.Is(err, domain.ErrPluginIdentity) {
			t.Fatal(bad, err)
		}
	}
	var bindings, active, creds, prefs, models int
	check := func(live, keys, preferred int) {
		t.Helper()
		err := db.QueryRow(ctx, `SELECT count(*),count(credential_id),(SELECT count(*) FROM provider_credentials),
            (SELECT count(*) FROM tenant_preferred_model_providers),(SELECT count(*) FROM provider_model_credentials) FROM providers`).Scan(&bindings, &active, &creds, &prefs, &models)
		if err != nil || bindings != 4 || active != live || creds != keys || prefs != preferred || models != 1 {
			t.Fatal(err, bindings, active, creds, prefs, models)
		}
	}
	version := "test:provider_configurations:tenant:" + tenant + ":source:provider_credentials:version"
	pgtest.Exec(t, db, `ALTER TABLE providers ADD CONSTRAINT prevent_unbind CHECK (credential_id IS NOT NULL)`)
	if err := store.RemovePluginCredentials(ctx, tenant, plugin); err == nil {
		t.Fatal("accepted incomplete cleanup")
	}
	check(4, 8, 4)
	if cache.Exists(ctx, target).Val() != 1 || cache.Exists(ctx, version).Val() != 0 {
		t.Fatal("rollback invalidated cache")
	}
	pgtest.Exec(t, db, `ALTER TABLE providers DROP CONSTRAINT prevent_unbind`)
	if err := store.RemovePluginCredentials(ctx, tenant, plugin); err != nil {
		t.Fatal(err)
	}
	check(3, 6, 3)
	if cache.Exists(ctx, target).Val() != 0 || cache.Exists(ctx, wildcard, suffix, foreign).Val() != 3 {
		t.Fatal("credential cache scope")
	}
	if cache.Get(ctx, version).Val() != "1" || cache.TTL(ctx, version).Val() != 6*time.Minute {
		t.Fatal("version or ttl")
	}
	if err := store.RemovePluginCredentials(ctx, tenant, plugin); err != nil {
		t.Fatal(err)
	}
	check(3, 6, 3)
}
