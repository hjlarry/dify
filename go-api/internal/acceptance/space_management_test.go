package acceptance_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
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

func TestSpaceOrphanReport(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	tenant, owner, known, orphan := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	var calls atomic.Int32
	var fail atomic.Bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != "GET" || r.URL.Path != "/knowledge-spaces" || !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") || r.URL.Query().Get("limit") != "100" {
			t.Error(r.Method, r.URL)
		}
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("cursor") == "" {
			_ = json.NewEncoder(w).Encode(object{"items": []object{{"id": orphan, "tenantId": tenant, "revision": 1, "slug": "new"}}, "nextCursor": "page 2"})
			return
		}
		if r.URL.Query().Get("cursor") != "page 2" {
			t.Error(r.URL)
		}
		if fail.Load() {
			w.WriteHeader(503)
			return
		}
		_ = json.NewEncoder(w).Encode(object{"items": []object{{"id": known, "tenantId": tenant, "revision": 1, "slug": "known"}}})
	}))
	defer upstream.Close()
	d.enableSpaces(upstream.URL, spaceKey(t))
	pgtest.Exec(t, db, "INSERT INTO tenants(id,name) VALUES($1,'Source')", tenant)
	run := d.controlCommand
	register := func(slug, remote string) string {
		return run("register", "--tenant-id", tenant, "--owner-account-id", owner, "--knowledge-space-id", remote, "--knowledge-space-revision", "1", "--provisioning-key", "dify:"+tenant+":"+slug)["control_space_id"].(string)
	}
	register("known", known)
	missing := register("missing", uuid.NewString())
	pgtest.Exec(t, db, "UPDATE knowledge_fs_control_spaces SET state='error' WHERE id=$1", missing)
	report := run("orphan-report", "--limit", "1")
	remote, local := report["remote_orphan_space_ids"].([]any), report["local_missing_remote_ids"].([]any)
	if calls.Load() != 2 || len(remote) != 1 || remote[0] != orphan || len(local) != 1 || local[0] != missing ||
		len(report["repaired_control_space_ids"].([]any))+len(report["cleanup_control_space_ids"].([]any)) != 0 {
		t.Fatal(report)
	}
	fail.Store(true)
	if out := d.operatorCommand(false, "", spaceCommand, "orphan-report"); strings.Contains(out, "remote_orphan_space_ids") {
		t.Fatal("partial report after failed page")
	}
	var ok bool
	if err := db.QueryRow(t.Context(), `SELECT count(*)=2 AND max(resource_version)=0 AND NOT EXISTS(SELECT 1 FROM knowledge_fs_lifecycle_outbox) FROM knowledge_fs_control_spaces`).Scan(&ok); err != nil || !ok {
		t.Fatal("report modified lifecycle", err)
	}
}

func TestSpaceCutoverStatus(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	tenant, ledger := uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, db, "INSERT INTO tenants(id,name) VALUES($1,'Legacy')", tenant)
	pgtest.Exec(t, db, `INSERT INTO knowledge_fs_workspace_cutover_ledgers(id,tenant_id,phase,source_revision_watermark,applied_revision_watermark,shadow_started_at,legacy_dependency_ready)
 VALUES($1,$2,'shadow','{"membership_epoch":9007199254740993}','{}','2026-11-02T00:01:02.1234',true)`, ledger, tenant)
	pgtest.Exec(t, db, `INSERT INTO knowledge_fs_migration_issues(tenant_id,ledger_id,issue_key,kind,details) VALUES ($1,$2,'i1','revision_drift','{"at":"sensitive"}')`, tenant, ledger)
	pgtest.Exec(t, db, `INSERT INTO knowledge_fs_migration_quarantine(tenant_id,ledger_id,source_kind,source_id,reason_code,disposition,details)
 VALUES ($1,$2,'subject','s1','unknown','isolate','{}'),($1,$2,'task','t1','pending','wait_for_completion','{}')`, tenant, ledger)
	raw := d.operatorCommand(false, "", spaceCommand, "legacy-check", "--tenant-id", tenant)
	var result object
	if json.Unmarshal([]byte(raw), &result) != nil || result["passed"] != false || !strings.Contains(raw, "9007199254740993") {
		t.Fatal(raw)
	}
	status := result["status"].(object)
	if status["open_issues"] != float64(1) || status["quarantine_count"] != float64(2) || status["unresolved_cutover_quarantine"] != float64(1) ||
		status["shadow_started_at"] != "2026-11-02T00:01:02.123400+00:00" || status["id"] != nil || strings.Contains(raw, ledger) {
		t.Fatal(raw)
	}
	pgtest.Exec(t, db, "UPDATE knowledge_fs_migration_issues SET status='resolved' WHERE ledger_id=$1", ledger)
	pgtest.Exec(t, db, "DELETE FROM knowledge_fs_migration_quarantine WHERE ledger_id=$1 AND source_kind='task'", ledger)
	if got := d.controlCommand("legacy-check", "--tenant-id", tenant); got["passed"] != true {
		t.Fatal(got)
	}
	if got := d.controlCommand("status", "--tenant-id", tenant); got["phase"] != "shadow" || got["open_issues"] != float64(0) || got["quarantine_count"] != float64(1) {
		t.Fatal(got)
	}
}
