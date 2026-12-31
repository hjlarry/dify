package repo_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/platform/blob"
	"github.com/langgenius/dify/go-api/internal/platform/crypto"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/provider/repo"
)

type resetFailure struct {
	blob.Store
	stage bool
	count int
}

func (s *resetFailure) Replace(ctx context.Context, key string, data []byte) error {
	if strings.HasSuffix(key, ".pending-reset") == s.stage {
		s.count++
		if s.count == 2 {
			return errors.New("test storage interruption")
		}
	}
	return s.Store.Replace(ctx, key, data)
}

func TestWorkspaceResetRecovery(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Open(t)
	cache := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: cache.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	disk := blob.Local{Root: t.TempDir(), SyncBeforePublish: true}
	v := repo.Vault{Pool: db, Keys: crypto.CredentialKeys{Objects: disk, Cache: client, Prefix: "check"}}
	prior := map[string]string{}
	for range 3 {
		id := uuid.NewString()
		ref, err := v.Keys.Create(ctx, id, false)
		if err != nil {
			t.Fatal(err)
		}
		prior[id] = ref
		pgtest.Exec(t, db, "INSERT INTO tenants(id,name,encrypt_public_key) VALUES($1,'test',$2)", id, ref)
		if _, err = v.Keys.Load(ctx, id, false, ref); err != nil {
			t.Fatal(err)
		}
	}
	pgtest.Exec(t, db, `INSERT INTO providers(tenant_id,provider_name,provider_type) SELECT id,'test','system' FROM tenants;
 INSERT INTO providers(tenant_id,provider_name,provider_type) SELECT id,'test','custom' FROM tenants;
 INSERT INTO provider_models(tenant_id,provider_name,model_name,model_type) SELECT id,'test','model','llm' FROM tenants;
 INSERT INTO tool_builtin_providers(tenant_id,user_id,provider) SELECT id,gen_random_uuid(),'test' FROM tenants;
 INSERT INTO tool_api_providers(tenant_id,user_id,name,schema,schema_type_str,tools_str,icon,credentials_str,description,custom_disclaimer)
 SELECT id,gen_random_uuid(),'test','{}','openapi','[]','','{}','','' FROM tenants;
 INSERT INTO tool_mcp_providers(tenant_id,user_id,name,server_identifier,server_url,server_url_hash,authed,tools)
 SELECT id,gen_random_uuid(),'test','test','local','hash',true,'[]' FROM tenants;
 INSERT INTO tool_builtin_providers(user_id,provider) VALUES(gen_random_uuid(),'unbound');`)
	check := func(custom int) {
		t.Helper()
		var ok bool
		if err := db.QueryRow(ctx, `SELECT (SELECT count(*) FROM providers WHERE provider_type='system')=3
   AND (SELECT count(*) FROM providers WHERE provider_type='custom')=$1
   AND (SELECT count(*) FROM provider_models)=$1
   AND (SELECT count(*) FROM tool_builtin_providers WHERE tenant_id IS NOT NULL)=$1
   AND (SELECT count(*) FROM tool_builtin_providers WHERE tenant_id IS NULL)=1
   AND (SELECT count(*) FROM tool_api_providers)=$1
   AND (SELECT count(*) FROM tool_mcp_providers)=$1`, custom).Scan(&ok); err != nil || !ok {
			t.Fatal("unexpected reset scope", custom, err)
		}
	}
	current := func(id string) string {
		t.Helper()
		var ref string
		if err := db.QueryRow(ctx, "SELECT encrypt_public_key FROM tenants WHERE id=$1", id).Scan(&ref); err != nil {
			t.Fatal(err)
		}
		return ref
	}
	if r, err := v.ResetWorkspaceKeys(ctx, true); err != nil || r.Workspaces != 3 || r.Recovered {
		t.Fatal("preview", r, err)
	}
	check(3)
	v.Keys.Objects = &resetFailure{Store: disk, stage: true}
	if _, err := v.ResetWorkspaceKeys(ctx, false); err == nil {
		t.Fatal("expected staging failure")
	}
	check(3)
	for id, ref := range prior {
		if ref != current(id) {
			t.Fatal("premature database write")
		}
		if _, err := (crypto.CredentialKeys{Objects: disk}).Load(ctx, id, false, ref); err != nil {
			t.Fatal("overwritten before commit", err)
		}
	}
	v.Keys.Objects = &resetFailure{Store: disk}
	if _, err := v.ResetWorkspaceKeys(ctx, false); err == nil {
		t.Fatal("expected publication failure")
	}
	check(0)
	committed := map[string]string{}
	for id, ref := range prior {
		committed[id] = current(id)
		if ref == committed[id] {
			t.Fatal("expected a new public reference")
		}
	}
	pgtest.Exec(t, db, `INSERT INTO providers(tenant_id,provider_name) SELECT id,'new' FROM tenants`)
	v.Keys.Objects = disk
	if r, err := v.ResetWorkspaceKeys(ctx, false); err != nil || !r.Recovered {
		t.Fatal(r, err)
	}
	if len(cache.Keys()) != 0 {
		t.Fatal("old key cache retained")
	}
	for id, ref := range committed {
		if ref != current(id) {
			t.Fatal("rotated twice on recovery")
		}
		if _, err := v.Keys.Load(ctx, id, false, ref); err != nil {
			t.Fatal("incomplete publication", err)
		}
	}
	var n int
	if err := db.QueryRow(ctx, "SELECT count(*) FROM providers WHERE provider_name='new'").Scan(&n); err != nil || n != 3 {
		t.Fatal("purged twice", n, err)
	}
}
