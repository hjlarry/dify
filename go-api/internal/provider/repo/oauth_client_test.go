package repo_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/provider/repo"
)

func TestPluginOAuthClientSnapshots(t *testing.T) {
	db := pgtest.Open(t)
	s := repo.Store{Pool: db}
	ctx := t.Context()
	sc := domain.Scope{Tenant: uuid.NewString(), Account: uuid.NewString()}
	id, _ := domain.ParseID("langgenius/demo/demo")
	tool, trigger := domain.OAuthProvider{ID: id}, domain.OAuthProvider{ID: id, Trigger: true}
	read := func(key domain.OAuthProvider) domain.OAuthClientSnapshot {
		t.Helper()
		got, err := s.ReadOAuthClient(ctx, sc, key)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	pgtest.Exec(t, db, "INSERT INTO trigger_oauth_system_clients(plugin_id,provider,encrypted_oauth_params) VALUES($1,$2,'system')", id.Plugin, id.Name)
	before := read(trigger)
	if before.ID != "" || before.System != "system" || uuid.Validate(before.SystemID) != nil || read(tool).SystemID != "" || read(tool).System != "" {
		t.Fatal("client namespace collision")
	}
	if err := s.SaveOAuthClient(ctx, sc, trigger, before, "trigger", true); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveOAuthClient(ctx, sc, trigger, before, "stale", true); !errors.Is(err, domain.ErrTriggerClientChanged) {
		t.Fatal(err)
	}
	snap := read(trigger)
	if err := s.SaveOAuthClient(ctx, sc, trigger, snap, "disabled", false); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveOAuthClient(ctx, sc, trigger, snap, "race", true); !errors.Is(err, domain.ErrTriggerClientChanged) {
		t.Fatal(err)
	}
	if got := read(trigger); got.Enabled || got.Sealed != "disabled" {
		t.Fatal(got)
	}
	if err := s.DeleteOAuthClient(ctx, sc, trigger); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveOAuthClient(ctx, sc, trigger, snap, "stale", true); !errors.Is(err, domain.ErrTriggerClientChanged) {
		t.Fatal(err)
	}
	if got := read(trigger); got.ID != "" || got.System != "system" {
		t.Fatal(got)
	}

	if err := s.SaveOAuthClient(ctx, sc, tool, read(tool), "initial", true); err != nil {
		t.Fatal(err)
	}
	client := read(tool)
	seed := func(tenant, source, configuration string) string {
		key := uuid.NewString()
		pgtest.Exec(t, db, `INSERT INTO end_user_connections(id,tenant_id,account_id,provider,credential_type,name,encrypted_credentials,status,oauth_client_source,oauth_client_configuration_id,expires_at)
   VALUES($1,$2,$3,$4,'oauth2','grant','encrypted','connected',$5,$6,now())`, key, tenant, sc.Account, id.String(), source, configuration)
		pgtest.Exec(t, db, `INSERT INTO app_connections(id,tenant_id,app_id,workflow_id,node_id,end_user_id,provider,connection_id)
    VALUES(gen_random_uuid(),$1,gen_random_uuid(),gen_random_uuid(),'n',gen_random_uuid(),$2,$3)`, tenant, id.String(), key)
		pgtest.Exec(t, db, `INSERT INTO session_connections(id,tenant_id,app_id,workflow_id,node_id,session_id,provider,connection_id)
    VALUES(gen_random_uuid(),$1,gen_random_uuid(),gen_random_uuid(),'n',gen_random_uuid(),$2,$3)`, tenant, id.String(), key)
		return key
	}
	check := func(key string, connected bool, rev int) {
		t.Helper()
		var active, choices, cleared bool
		var revision int
		err := db.QueryRow(ctx, `SELECT (status='connected' AND encrypted_credentials='encrypted' AND expires_at IS NOT NULL),
   EXISTS(SELECT 1 FROM app_connections WHERE connection_id=c.id) AND EXISTS(SELECT 1 FROM session_connections WHERE connection_id=c.id),
   (status='reconnect_required' AND encrypted_credentials='' AND expires_at IS NULL AND
    NOT EXISTS(SELECT 1 FROM app_connections WHERE connection_id=c.id) AND NOT EXISTS(SELECT 1 FROM session_connections WHERE connection_id=c.id)),revision
   FROM end_user_connections c WHERE id=$1`, key).Scan(&active, &choices, &cleared, &revision)
		if err != nil || active != connected || choices != connected || cleared == connected || revision != rev {
			t.Fatalf("unexpected state %v %v %v rev=%d %v", active, choices, cleared, revision, err)
		}
	}
	affected := seed(sc.Tenant, "workspace", client.ID)
	controls := []string{seed(uuid.NewString(), "workspace", client.ID), seed(sc.Tenant, "workspace", uuid.NewString()), seed(sc.Tenant, "platform", client.ID)}
	if err := s.SaveOAuthClient(ctx, sc, tool, client, "initial", true); err != nil {
		t.Fatal(err)
	}
	check(affected, true, 1)
	// Force an error after the client and grants are updated. The revision and
	// choice removal have to roll back with the client in the same transaction.
	pgtest.Exec(t, db, `CREATE FUNCTION fail_choice_clear() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'rejected'; END $$`)
	pgtest.Exec(t, db, `CREATE TRIGGER fail_choice_clear BEFORE DELETE ON session_connections FOR EACH ROW EXECUTE FUNCTION fail_choice_clear()`)
	if err := s.SaveOAuthClient(ctx, sc, tool, client, "rolled-back", true); err == nil {
		t.Fatal("expected choice deletion failure")
	}
	if read(tool) != client {
		t.Fatal("client committed before grants")
	}
	check(affected, true, 1)
	pgtest.Exec(t, db, "DROP TRIGGER fail_choice_clear ON session_connections")
	if err := s.SaveOAuthClient(ctx, sc, tool, client, "changed", true); err != nil {
		t.Fatal(err)
	}
	check(affected, false, 2)
	if err := s.SaveOAuthClient(ctx, sc, tool, client, "stale", true); !errors.Is(err, domain.ErrToolClientChanged) {
		t.Fatal(err)
	}
	if err := s.SaveOAuthClient(ctx, sc, tool, read(tool), "changed", false); err != nil {
		t.Fatal(err)
	}
	check(affected, false, 3)
	for range 2 {
		if err := s.DeleteOAuthClient(ctx, sc, tool); err != nil {
			t.Fatal(err)
		}
	}
	check(affected, false, 4)
	for _, key := range controls {
		check(key, true, 1)
	}
}
