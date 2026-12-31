package transport_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/crypto"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestAgentPATRotation(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	agent := f.call("POST", "/agent", `{"name":"Editor 文字"}`, 201)["id"].(string)
	path := "/agent/" + agent + "/difyctl-pat"
	sql := func(query string, args ...any) { t.Helper(); pgtest.Exec(t, f.db, query, args...) }
	check := func(query string, args ...any) {
		t.Helper()
		var ok bool
		if err := f.db.QueryRow(ctx, query, args...).Scan(&ok); err != nil || !ok {
			t.Fatal(query, err)
		}
	}
	disabled := func(method string) {
		t.Helper()
		if got := f.call(method, path, "", 200); len(got) != 1 || got["enabled"] != false {
			t.Fatal("unexpected status for disabled Agent token")
		}
	}
	disabled("GET")
	initial := f.call("POST", path, "", 200)
	if len(initial) != 6 || initial["status"] != "active" || initial["is_owner"] != true || initial["last_used_at"] != nil || initial["enabled"] != true || initial["issuer_name"] == nil {
		t.Fatal("agent token response contract")
	}
	var public, cipher, id string
	if err := f.db.QueryRow(ctx, `SELECT t.encrypt_public_key,g.difyctl_pat_encrypted,g.difyctl_pat_id::text
        FROM agents g JOIN tenants t ON t.id=g.tenant_id WHERE g.id=$1`, agent).Scan(&public, &cipher, &id); err != nil {
		t.Fatal(err)
	}
	key, err := (crypto.CredentialKeys{Root: f.auth.Config.StoragePath}).Load(ctx, f.tenant, false, public)
	if err != nil {
		t.Fatal(err)
	}
	issued, err := crypto.DecryptToken(cipher, key)
	if err != nil || len(issued) < 5 || initial["secret_last_four"] != issued[len(issued)-4:] {
		t.Fatal("could not open Agent credential")
	}
	raw, _ := json.Marshal(initial)
	for _, value := range []string{issued, cipher, id} {
		if bytes.Contains(raw, []byte(value)) {
			t.Fatal("unexpected credential in response")
		}
	}
	grant, err := f.auth.PersonalGrant(ctx, issued)
	if err != nil || grant.Account != f.account || grant.Token != id || grant.WorkspaceMode != "none" || grant.ResourceMode != "none" || grant.DiscoversWorkspace(f.tenant) {
		t.Fatal("unexpected initial grant", err)
	}
	check("SELECT name='Agent: Editor 文字' AND expires_at IS NULL FROM personal_access_tokens WHERE id=$1", id)
	if f.call("GET", path, "", 200)["last_used_at"] == nil {
		t.Fatal("usage not visible")
	}

	sql(`CREATE FUNCTION fail_token_bind() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'busy'; END; $$;
        CREATE TRIGGER fail_token_bind BEFORE UPDATE OF difyctl_pat_id ON agents FOR EACH ROW EXECUTE FUNCTION fail_token_bind()`)
	f.call("POST", path, "", 503)
	check("SELECT count(*)=1 AND bool_and(id=$1 AND revoked_at IS NULL) FROM personal_access_tokens", id)
	sql("DROP TRIGGER fail_token_bind ON agents")
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			status, raw, err := f.send("POST", path, "")
			if err != nil || status != 200 || strings.Contains(string(raw), issued) {
				t.Error("Agent rotation failed", status, err)
			}
		})
	}
	wg.Wait()
	check("SELECT count(*)=5 AND count(*) FILTER(WHERE revoked_at IS NULL)=1 FROM personal_access_tokens")
	check(`SELECT p.revoked_at IS NULL AND p.id<>$2 FROM agents g JOIN personal_access_tokens p ON p.id=g.difyctl_pat_id WHERE g.id=$1`, agent, id)
	if _, err = f.auth.PersonalGrant(ctx, issued); err == nil {
		t.Fatal("rotated token still usable")
	}
	sql("UPDATE personal_access_tokens SET account_id=$1 WHERE revoked_at IS NULL", uuid.NewString())
	if got := f.call("GET", path, "", 200); got["is_owner"] != false || got["status"] != "access_issue" || got["issuer_name"] != nil {
		t.Fatal("missing account")
	}
	sql("UPDATE personal_access_tokens SET revoked_at=now() WHERE revoked_at IS NULL")
	if f.call("GET", path, "", 200)["status"] != "revoked" {
		t.Fatal("missing revocation state")
	}
	f.call("POST", path, "", 200)
	disabled("DELETE")
	disabled("DELETE")
	disabled("GET")
	check("SELECT difyctl_pat_id IS NULL AND difyctl_pat_encrypted IS NULL FROM agents WHERE id=$1", agent)
	check("SELECT count(*)=0 FROM personal_access_tokens WHERE revoked_at IS NULL")
	sql("UPDATE agents SET difyctl_pat_id=gen_random_uuid() WHERE id=$1", agent)
	if got := f.call("GET", path, "", 200); got["enabled"] != true || got["status"] != "revoked" || got["secret_last_four"] != nil {
		t.Fatal("dangling token")
	}
	sql("UPDATE agents SET status='archived' WHERE id=$1", agent)
	f.call("GET", path, "", 404)
	f.call("DELETE", path, "", 409)
	f.call("POST", path, "", 409)
}

func TestAgentPATPermissions(t *testing.T) {
	f := setup(t)
	agent := f.call("POST", "/agent", `{"name":"Reader"}`, 201)["id"].(string)
	path := "/agent/" + agent + "/difyctl-pat"
	pgtest.Exec(t, f.db, "UPDATE tenant_account_joins SET role='normal' WHERE account_id=$1", f.account)
	f.call("GET", path, "", 200)
	f.call("POST", path, "", 403)
	f.call("DELETE", path, "", 403)
	access := &rosterAccess{denied: true}
	f.auth.Enterprise = access
	f.auth.Config.RBACEnabled = true
	for method, scene := range map[string]string{"GET": "agent_preview", "POST": "agent_edit", "DELETE": "agent_edit"} {
		f.call(method, path, "", 403)
		if access.scene != scene || access.id != agent || access.kind != "agent" {
			t.Fatal(access)
		}
	}
}
