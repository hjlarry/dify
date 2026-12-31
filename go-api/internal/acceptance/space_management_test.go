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
