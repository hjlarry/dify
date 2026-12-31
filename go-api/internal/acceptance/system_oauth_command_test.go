package acceptance_test

import (
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/crypto"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestSystemOAuthCommands(t *testing.T) {
	db := pgtest.Open(t)
	ctx := t.Context()
	d := isolated(t, db, modelDaemon(t))
	const key = "instance-test-only"
	d.env = append(d.env, "SECRET_KEY="+key)
	const (
		tool    = "setup-system-tool-oauth-client"
		trigger = "setup-system-trigger-oauth-client"
		source  = "setup-datasource-oauth-client"
		raw     = `{"client_id":"fixture","client_secret":"sensitive-value","scope":["a","b"]}`
		next    = `{"client_id":"changed","client_secret":"sensitive-next"}`
		name    = "langgenius/jina_tool/jina"
	)
	invoke := func(success bool, input string, args ...string) string {
		t.Helper()
		out := d.operatorCommand(success, input, args...)
		for _, token := range []string{key, "sensitive-", "client_secret"} {
			if strings.Contains(out, token) {
				t.Fatal("operator printed private input")
			}
		}
		return out
	}
	for _, command := range []string{tool, trigger, source} {
		invoke(false, "", command, "--provider", "missing/part", "--client-params", raw)
		invoke(false, "", command, "--provider", "jina", "--client-params", `[{"client_secret":"sensitive-invalid"}]`)
	}
	get := func(query string) (string, string) {
		t.Helper()
		var id, value string
		if err := db.QueryRow(ctx, query).Scan(&id, &value); err != nil {
			t.Fatal(err)
		}
		return id, value
	}
	const toolRow = `SELECT id::text,encrypted_oauth_params FROM tool_oauth_system_clients WHERE plugin_id='langgenius/jina_tool' AND provider='jina'`
	const triggerRow = `SELECT id::text,encrypted_oauth_params FROM trigger_oauth_system_clients WHERE plugin_id='langgenius/jina' AND provider='jina'`
	const sourceRow = `SELECT id::text,system_credentials->>'client_id' FROM datasource_oauth_params WHERE plugin_id='custom/source' AND provider='jina'`
	invoke(true, "jina\n"+raw+"\n", tool)
	toolID, value := get(toolRow)
	decoded, err := crypto.DecryptSystemParams(key, value)
	if err != nil || decoded["client_id"] != "fixture" || strings.Contains(value, "sensitive-") {
		t.Fatal("tool params", err)
	}
	// Two matching platform grants, plus workspace, other client and other provider controls.
	pgtest.Exec(t, db, `INSERT INTO end_user_connections(id,tenant_id,account_id,provider,credential_type,name,encrypted_credentials,status,oauth_client_source,oauth_client_configuration_id,expires_at)
 SELECT gen_random_uuid(),gen_random_uuid(),gen_random_uuid(),CASE WHEN n=5 THEN 'other/source/provider' ELSE $1::text END,
 'oauth2',n::text,'encrypted','connected',CASE WHEN n=3 THEN 'workspace' ELSE 'platform' END,
 CASE WHEN n=4 THEN gen_random_uuid() ELSE $2::uuid END,now() FROM generate_series(1,5)n`, name, toolID)
	pgtest.Exec(t, db, `INSERT INTO app_connections(id,tenant_id,app_id,workflow_id,node_id,end_user_id,provider,connection_id)
 SELECT gen_random_uuid(),tenant_id,gen_random_uuid(),gen_random_uuid(),'n',gen_random_uuid(),provider,id FROM end_user_connections`)
	pgtest.Exec(t, db, `INSERT INTO session_connections(id,tenant_id,app_id,workflow_id,node_id,session_id,provider,connection_id)
 SELECT gen_random_uuid(),tenant_id,gen_random_uuid(),gen_random_uuid(),'n',gen_random_uuid(),provider,id FROM end_user_connections`)
	verify := func(rotated bool) {
		t.Helper()
		id, sealed := get(toolRow)
		if id != toolID || (sealed == value) == rotated {
			t.Fatal("tool identity or ciphertext changed unexpectedly")
		}
		var n int
		var ok bool
		err := db.QueryRow(ctx, `SELECT count(*),bool_and(CASE WHEN $1::boolean AND c.name IN ('1','2') THEN
   c.status='reconnect_required' AND c.encrypted_credentials='' AND c.expires_at IS NULL AND c.revision=2 AND a.id IS NULL AND s.id IS NULL
   ELSE c.status='connected' AND c.encrypted_credentials='encrypted' AND c.expires_at IS NOT NULL AND c.revision=1 AND a.id IS NOT NULL AND s.id IS NOT NULL END)
   FROM end_user_connections c LEFT JOIN app_connections a ON c.id=a.connection_id LEFT JOIN session_connections s ON c.id=s.connection_id`, rotated).Scan(&n, &ok)
		if err != nil || n != 5 || !ok {
			t.Fatal("grant or choice mismatch", n, err)
		}
	}
	invoke(true, "", tool, "--provider", name, "--client-params", `{"scope":["a","b"],"client_secret":"sensitive-value","client_id":"fixture"}`)
	verify(false)
	pgtest.Exec(t, db, `CREATE FUNCTION reject_oauth_change() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'insert rejected'; END $$`)
	pgtest.Exec(t, db, `CREATE TRIGGER deny_clear BEFORE DELETE ON session_connections FOR EACH ROW EXECUTE FUNCTION reject_oauth_change()`)
	invoke(false, "", tool, "--provider", name, "--client-params", next)
	verify(false)
	pgtest.Exec(t, db, `DROP TRIGGER deny_clear ON session_connections`)
	invoke(true, "", tool, "--provider", name, "--client-params", next)
	verify(true)

	for _, tc := range []struct{ command, provider, row, table string }{
		{trigger, "jina", triggerRow, "trigger_oauth_system_clients"},
		{source, "custom/source/jina", sourceRow, "datasource_oauth_params"},
	} {
		run := func(ok bool, payload string) {
			t.Helper()
			invoke(ok, "", tc.command, "--provider", tc.provider, "--client-params", payload)
		}
		run(true, raw)
		old, stored := get(tc.row)
		pgtest.Exec(t, db, "CREATE TRIGGER deny_replace BEFORE INSERT ON "+tc.table+" FOR EACH ROW EXECUTE FUNCTION reject_oauth_change()")
		run(false, next)
		if id, v := get(tc.row); id != old || v != stored {
			t.Fatal("replacement failed to roll back", tc.command)
		}
		pgtest.Exec(t, db, "DROP TRIGGER deny_replace ON "+tc.table)
		run(true, next)
		id, v := get(tc.row)
		if id == old || v == stored {
			t.Fatal("not replaced", tc.command)
		}
		if tc.command == trigger {
			m, err := crypto.DecryptSystemParams(key, v)
			if err != nil || m["client_id"] != "changed" {
				t.Fatal("trigger params", err)
			}
		} else if v != "changed" {
			t.Fatal("datasource config")
		}
		verify(true)
	}
}
