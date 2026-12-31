package acceptance_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/crypto"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestTransformSourceCommand(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	tenant, missing := uuid.NewString(), uuid.NewString()
	keys := crypto.CredentialKeys{Root: d.dir + "/storage"}
	public, err := keys.Create(ctx, tenant, false)
	if err != nil {
		t.Fatal(err)
	}
	encrypt, err := keys.Encryptor(ctx, tenant, public)
	if err != nil {
		t.Fatal(err)
	}
	decrypt, err := keys.Decryptor(ctx, tenant, public)
	if err != nil {
		t.Fatal(err)
	}
	token, api := uuid.NewString(), uuid.NewString()
	sealed, err := encrypt(api)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(object{"config": object{"api_key": sealed, "base_url": "https://crawl.example"}})
	if err != nil {
		t.Fatal(err)
	}
	pgtest.Exec(t, db, `INSERT INTO tenants(id,name,encrypt_public_key) VALUES($1,'Migration',$2)`, tenant, public)
	pgtest.Exec(t, db, `INSERT INTO data_source_oauth_bindings(tenant_id,provider,access_token,source_info,disabled)
 VALUES($1,'notion',$2,'{"workspace_id":"w","workspace_name":"资料","workspace_icon":"icon","extra":"irrelevant"}',true),
 ($3,'notion',$2,'{}',false),($1,'other',$2,'{}',false)`, tenant, token, missing)
	pgtest.Exec(t, db, `INSERT INTO data_source_api_key_auth_bindings(tenant_id,category,provider,credentials,disabled,created_at) VALUES
 ($1,'website','firecrawl',NULL,false,'2024-01-01'),($1,'website','firecrawl',$2,true,'2024-01-02'),
 ($1,'website','jinareader',$2,false,'2024-01-01'),($1,'website','other',$2,false,'2024-01-01')`, tenant, string(raw))
	const command = "transform-datasource-credentials"
	run := func(success bool, input string, args ...string) string {
		t.Helper()
		out := d.operatorCommand(success, input, append([]string{command}, args...)...)
		for _, secret := range []string{token, api, sealed} {
			if strings.Contains(out, secret) {
				t.Fatal("exposed datasource credentials")
			}
		}
		return out
	}
	count := func(want int) {
		t.Helper()
		var n int
		if err := db.QueryRow(ctx, "SELECT count(*) FROM datasource_providers").Scan(&n); err != nil || n != want {
			t.Fatal(n, err)
		}
	}
	run(false, "", "--environment", "invalid")
	out := run(true, "", "--dry-run", "--environment", "online")
	for _, field := range []string{"notion", "firecrawl", "jina", "skipped"} {
		if !strings.Contains(out, `"`+field+`":1`) {
			t.Fatal("unexpected preview count", field)
		}
	}
	count(0)
	run(true, "offline\n")
	count(3)
	var id, notion string
	err = db.QueryRow(ctx, `SELECT id::text,encrypted_credentials->>'integration_secret' FROM datasource_providers WHERE tenant_id=$1
 AND name='Auth 1' AND provider='notion_datasource' AND plugin_id='langgenius/notion_datasource' AND auth_type='oauth2'
 AND avatar_url='icon' AND NOT is_default AND user_id IS NULL AND visibility='all_team_members'
 AND encrypted_credentials-'integration_secret'='{"workspace_id":"w","workspace_name":"资料","workspace_icon":"icon"}'::jsonb`, tenant).Scan(&id, &notion)
	if err != nil {
		t.Fatal(err)
	}
	if clear, err := decrypt(notion); err != nil || clear != token || notion == token {
		t.Fatal("invalid Notion token")
	}
	var n int
	err = db.QueryRow(ctx, `SELECT count(*) FROM datasource_providers WHERE tenant_id=$1 AND auth_type='api-key' AND NOT is_default AND avatar_url='default' AND (
 (name='Auth 2' AND provider='firecrawl' AND plugin_id='langgenius/firecrawl_datasource'
 AND encrypted_credentials=jsonb_build_object('firecrawl_api_key',$2::text,'base_url','https://crawl.example')) OR
 (name='Auth 1' AND provider='jinareader' AND plugin_id='langgenius/jina_datasource'
 AND encrypted_credentials=jsonb_build_object('integration_secret',$2::text)))`, tenant, sealed).Scan(&n)
	if err != nil || n != 2 {
		t.Fatal("legacy ciphertext changed", err)
	}
	pgtest.Exec(t, db, `UPDATE datasource_providers SET name='Renamed',is_default=true WHERE id=$1`, id)
	// Simulate the random target ID assigned by the original Python CLI.
	pgtest.Exec(t, db, `UPDATE datasource_providers SET id=gen_random_uuid() WHERE provider='jinareader'`)
	out = run(true, "\n")
	if !strings.Contains(out, `"skipped":4`) {
		t.Fatal("replay did not reuse existing credentials")
	}
	count(3)
	pgtest.Exec(t, db, `DELETE FROM datasource_providers WHERE provider='firecrawl'`)
	pgtest.Exec(t, db, `INSERT INTO data_source_api_key_auth_bindings(tenant_id,category,provider,credentials)
 VALUES($1,'website','firecrawl',$2)`, tenant, api)
	out = run(false, "", "--environment=offline")
	if !strings.Contains(out, tenant) || !strings.Contains(out, "firecrawl") {
		t.Fatal("missing failure location")
	}
	count(2)
	pgtest.Exec(t, db, `UPDATE data_source_api_key_auth_bindings SET credentials=$2 WHERE credentials=$1`, api, string(raw))
	run(true, "", "--environment=offline")
	count(4)
	pgtest.Exec(t, db, `UPDATE datasource_providers SET encrypted_credentials='{}',is_default=true WHERE provider='jinareader'`)
	run(false, "", "--environment=offline")
	err = db.QueryRow(ctx, `SELECT count(*) FROM datasource_providers WHERE (id=$1 AND name='Renamed' AND is_default AND encrypted_credentials->>'integration_secret'=$2)
 OR (provider='jinareader' AND is_default AND encrypted_credentials='{}')`, id, notion).Scan(&n)
	if err != nil || n != 2 {
		t.Fatal("overwrote an existing credential", err)
	}
}
