package spaceaccess_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/repo/spaceaccess"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func TestSyncAppSpaceBindings(t *testing.T) {
	ctx, pool := t.Context(), pgtest.Open(t)
	tenant, app, creator, actor, space := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec := func(s string, args ...any) { t.Helper(); pgtest.Exec(t, pool, s, args...) }
	exec(`INSERT INTO tenants(id,name) VALUES($1,'tenant')`, tenant)
	exec(`INSERT INTO apps(id,tenant_id,name,mode,enable_site,enable_api) VALUES($1,$2,'Assistant','agent',true,true)`, app, tenant)
	exec(`INSERT INTO knowledge_fs_control_spaces(id,tenant_id,owner_account_id,provisioning_key,knowledge_space_id,state)
 VALUES ($1,$2,$3,'seed',gen_random_uuid(),'active')`, space, tenant, creator)
	exec(`INSERT INTO knowledge_fs_authorization_revisions(tenant_id,control_space_id) VALUES($1,$2)`, tenant, space)
	sync := func(user, channel string, ids ...string) error {
		return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			return spaceaccess.SyncApp(ctx, sqlc.New(tx), tenant, app, user, channel, ids)
		})
	}
	verify := func(state string, rev, jobs int) {
		t.Helper()
		var count int
		err := pool.QueryRow(ctx, `SELECT count(*) FROM app_knowledge_fs_space_joins b
 JOIN knowledge_fs_authorization_revisions r USING(tenant_id,control_space_id)
 WHERE tenant_id=$1 AND app_id=$2 AND control_space_id=$3 AND join_type='agent'
 AND status=$4 AND revision=$5 AND external_access_epoch=$5+1 AND created_by_account_id=$6
 AND ((status='revoked' AND revoked_at IS NOT NULL AND revoked_by_account_id=$7)
 OR (status='active' AND revoked_at IS NULL AND revoked_by_account_id IS NULL))
 AND revoke_sequence=$8 AND (SELECT count(*) FROM knowledge_fs_lifecycle_outbox
 WHERE tenant_id=$1 AND operation='revoke' AND command_payload->>'reason_code'='app_binding_revoked'
 AND command_payload->>'principal'='dify-app:'||$2::uuid::text)=$8`, tenant, app, space, state, rev, creator, actor, jobs).Scan(&count)
		if err != nil || count != 1 {
			t.Fatalf("%s revision=%d jobs=%d count=%d: %v", state, rev, jobs, count, err)
		}
	}
	if err := sync(creator, "workflow", space); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("wrong channel: %v", err)
	}
	if err := sync(creator, "agent", space, space); err != nil {
		t.Fatal(err)
	}
	if err := sync(actor, "agent", space); err != nil {
		t.Fatal(err)
	}
	verify("active", 0, 0)
	audit := func(kind, grant string) {
		exec(`INSERT INTO knowledge_fs_capability_issuance_audits(tenant_id,control_space_id,trace_id,jti_hash,claims_summary)
 VALUES ($1,$2,gen_random_uuid()::text,gen_random_uuid()::text,json_build_object('subject',$3::text,'caller_kind',$4::text,'grant_id',$5::text))`, tenant, space, "dify-app:"+app, kind, grant)
	}
	audit("agent", "malformed")
	if err := sync(actor, "agent"); !errors.Is(err, spaceaccess.ErrInconsistent) {
		t.Fatalf("malformed audit: %v", err)
	}
	verify("active", 0, 0)
	exec(`DELETE FROM knowledge_fs_capability_issuance_audits WHERE tenant_id=$1`, tenant)
	audit("workflow", "ignored")
	audit("agent", uuid.NewString())
	for range 2 {
		if err := sync(actor, "agent"); err != nil {
			t.Fatal(err)
		}
		verify("revoked", 1, 1)
	}
	if err := sync(actor, "agent", space, uuid.NewString()); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("missing epoch: %v", err)
	}
	verify("revoked", 1, 1)
	results := make(chan error, 2)
	for range 2 {
		go func() { results <- sync(actor, "agent", space) }()
	}
	for range 2 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	verify("active", 2, 1)
}
