package acceptance_test

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

const spaceCommand = "knowledge-fs-control-space"

func (d *deployment) controlCommand(args ...string) object {
	d.T.Helper()
	raw := d.run("worker", append([]string{spaceCommand}, args...)...)
	var v object
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		d.T.Fatal("expected JSON from", args[0], err, raw)
	}
	return v
}

func TestSpaceManagementCommands(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	tenant, owner, remote := uuid.NewString(), uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, db, "INSERT INTO tenants(id,name) VALUES($1,'Target')", tenant)
	pgtest.Exec(t, db, "INSERT INTO accounts(id,name,email) VALUES($1,'Owner','owner@example.test')", owner)
	pgtest.Exec(t, db, "INSERT INTO tenant_account_joins(tenant_id,account_id,role) VALUES($1,$2,'owner')", tenant, owner)
	run := d.controlCommand
	if got := run("dry-run"); got["total"] != float64(0) || len(got["by_state"].(object)) != 0 {
		t.Fatal(got)
	}
	args := []string{"register", "--tenant-id", tenant, "--owner-account-id", owner, "--provisioning-key", "stable", "--knowledge-space-id", remote, "--knowledge-space-revision", "8"}
	got := run(args...)
	id := got["control_space_id"].(string)
	if uuid.Validate(id) != nil || got["replayed"] != false {
		t.Fatal(got)
	}
	pgtest.Exec(t, db, "DELETE FROM knowledge_fs_control_space_permissions WHERE control_space_id=$1", id)
	args[len(args)-1] = "10"
	if got = run(args...); got["replayed"] != true || got["control_space_id"] != id {
		t.Fatal(got)
	}
	var ok bool
	if err := db.QueryRow(t.Context(), `SELECT EXISTS(SELECT 1 FROM knowledge_fs_control_spaces c
        JOIN knowledge_fs_control_space_permissions p ON p.control_space_id=c.id
        JOIN knowledge_fs_authorization_revisions r ON r.control_space_id=c.id
        WHERE c.id=$1 AND c.lifecycle_operation_id IS NOT NULL AND c.knowledge_space_revision=8
        AND p.account_id=c.owner_account_id AND p.role='owner' AND p.status='active')`, id).Scan(&ok); err != nil || !ok {
		t.Fatal(ok, err)
	}
	fail := func(args ...string) {
		t.Helper()
		d.operatorCommand(false, "", append([]string{spaceCommand}, args...)...)
	}
	args[6] = "other-key"
	fail(args...)
	fix := []string{"repair", "--tenant-id", tenant, "--control-space-id", id, "--expected-resource-version", "0", "--knowledge-space-id", remote, "--knowledge-space-revision", "9"}
	fail(fix...)
	pgtest.Exec(t, db, "UPDATE knowledge_fs_control_spaces SET state='error',last_error_code='unavailable' WHERE id=$1", id)
	fix[10] = "7"
	fail(fix...)
	fix[10] = "9"
	fix[8] = uuid.NewString()
	fail(fix...)
	fix[8] = remote
	if got = run(fix...); got["state"] != "active" || got["control_space_id"] != id {
		t.Fatal(got)
	}
	pgtest.Exec(t, db, "UPDATE knowledge_fs_control_spaces SET state='error' WHERE id=$1", id)
	fail(fix...)
	pgtest.Exec(t, db, "UPDATE knowledge_fs_control_spaces SET deletion_irreversible_at=now() WHERE id=$1", id)
	fix[6] = "1"
	fail(fix...)
	if got = run("dry-run", "--tenant-id", tenant); got["total"] != float64(1) || got["irreversible_deletions"] != float64(1) || got["by_state"].(object)["error"] != float64(1) {
		t.Fatal(got)
	}
}

func TestSpaceWorkspaceCleanup(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	const tenant = "00000000-0000-0000-0000-000000000001"
	const first = "00000000-0000-0000-0000-000000000002"
	const second = "00000000-0000-0000-0000-000000000003"
	other := uuid.NewString()
	pgtest.Exec(t, db, "INSERT INTO tenants(id,name) VALUES($1,'Target'),($2,'Other')", tenant, other)
	pgtest.Exec(t, db, `INSERT INTO knowledge_fs_control_spaces(id,tenant_id,owner_account_id,provisioning_key,state,knowledge_space_id)
        VALUES ($1,$3,gen_random_uuid(),'first','active',gen_random_uuid()),($2,$3,gen_random_uuid(),'second','provisioning',null),
        (gen_random_uuid(),$3,gen_random_uuid(),'terminal','deleted',null),(gen_random_uuid(),$4,gen_random_uuid(),'other','active',gen_random_uuid())`,
		first, second, tenant, other)
	pgtest.Exec(t, db, `WITH issued AS (
        INSERT INTO api_tokens(tenant_id,type,token) VALUES ($1,'dataset','only'),($1,'dataset','late'),($2,'dataset','other') RETURNING *
    ) INSERT INTO dataset_api_token_bindings(id,api_token_id,control_space_id,resource_type)
        SELECT gen_random_uuid(),i.id,c.id,'knowledge_fs_space' FROM issued i JOIN knowledge_fs_control_spaces c ON c.tenant_id=i.tenant_id
        WHERE (i.token,c.provisioning_key) IN (('only','first'),('late','terminal'),('other','other'))`, tenant, other)
	const request = "workspace-delete-request"
	const final = "workspace-delete-finalize"
	run := d.controlCommand
	fail := func(args ...string) {
		t.Helper()
		d.operatorCommand(false, "", append([]string{spaceCommand}, args...)...)
	}
	check := func(sql string) {
		t.Helper()
		var ok bool
		if err := db.QueryRow(t.Context(), sql, tenant).Scan(&ok); err != nil || !ok {
			t.Fatal("workspace control state", sql, err)
		}
	}
	if got := run(request, "--tenant-id", tenant); got["total"] != float64(3) || got["apply"] != false {
		t.Fatal(got)
	}
	check(`SELECT count(*)=0 FROM knowledge_fs_lifecycle_outbox WHERE tenant_id=$1`)
	fail(final, "--tenant-id", tenant)
	for i := range 2 {
		got := run(request, "--tenant-id", tenant, "--apply")
		commands := got["operation_ids"].([]any)
		// Python uuid.uuid5(uuid.NAMESPACE_URL, "dify-kfs-workspace-cleanup:<tenant>:<control>")
		if len(commands) != 2 || commands[0] != "38ab421b-399c-545e-ac95-c3c0aa53d139" || commands[1] != "459e7e2b-573f-5854-b104-97d977789bab" {
			t.Fatal(got)
		}
		if i == 0 {
			pgtest.Exec(t, db, "UPDATE knowledge_fs_lifecycle_outbox SET status='dead_letter',completed_at=now() WHERE control_space_id=$1", first)
		}
	}
	check(`SELECT count(*)=2 AND count(*) FILTER(WHERE status='retry')=1 FROM knowledge_fs_lifecycle_outbox WHERE tenant_id=$1`)
	check(`SELECT count(*)=1 AND min(token)='late' FROM api_tokens WHERE tenant_id=$1`)
	fail(final, "--tenant-id", tenant, "--apply", "--acknowledge-control-plane-purge")
	pgtest.Exec(t, db, "UPDATE knowledge_fs_lifecycle_outbox SET status='succeeded',completed_at=now() WHERE tenant_id=$1", tenant)
	pgtest.Exec(t, db, "UPDATE knowledge_fs_control_spaces SET state='deleted' WHERE tenant_id=$1", tenant)
	fail(final, "--tenant-id", tenant, "--apply")
	if got := run(final, "--tenant-id", tenant); got["ready"] != true {
		t.Fatal(got)
	}
	check(`SELECT count(*)=3 FROM knowledge_fs_control_spaces WHERE tenant_id=$1`)
	if got := run(final, "--tenant-id", tenant, "--apply", "--acknowledge-control-plane-purge"); got["purged_control_spaces"] != float64(3) {
		t.Fatal(got)
	}
	check(`SELECT NOT EXISTS(SELECT 1 FROM knowledge_fs_lifecycle_outbox WHERE tenant_id=$1) AND
        NOT EXISTS(SELECT 1 FROM knowledge_fs_control_spaces WHERE tenant_id=$1) AND
        (SELECT count(*)=1 AND min(token)='other' FROM api_tokens) AND
        EXISTS(SELECT 1 FROM knowledge_fs_control_spaces WHERE provisioning_key='other')`)
}
