package acceptance_test

import (
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func smokeEvidence(tenant, owner string) object {
	checks, refs := object{}, object{}
	for _, k := range []string{"authorization", "list_spaces", "create_space", "query", "upload", "stream", "deletion"} {
		checks[k] = true
		refs[k] = "proof-" + k
	}
	return object{"schema_version": "knowledge-fs-p8-cutover-smoke/v1", "tenant_id": tenant, "environment": "production",
		"operator": "operator", "operator_account_id": owner, "observed_at": "2026-01-03T09:00:00.1+08:00", "checks": checks, "evidence_references": refs}
}

func observationStart(tenant, version string) []string {
	return []string{"observe", "--tenant-id", tenant, "--expected-cas-version", version, "--started-at", "2026-01-04T00:00:00Z",
		"--window-ends-at", "2026-01-05T00:00:00Z", "--maximum-task-expires-at", "2026-01-06T00:00:00Z"}
}

func TestSpaceObservation(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	tenant, actor := uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, db, `INSERT INTO knowledge_fs_workspace_cutover_ledgers(tenant_id,phase,freeze_at,cutover_at,rollback_cutoff_at,
  source_revision_watermark,applied_revision_watermark,product_routes_enabled,capability_v2_enabled,integrated_mode_enabled,legacy_acl_read_only,remote_activation_id,remote_activation_revision,remote_activation_digest,
 remote_activation_control_space_id,remote_activation_activated_at,remote_activation_updated_at,remote_activation_acknowledged_at,remote_activation_applied,remote_activation_replayed)
 VALUES($1,'cutover','2026-01-02','2026-01-03',now()+interval '1 day','{}','{}',true,true,true,true,'immutable',7,'digest',gen_random_uuid(),now(),now(),now(),true,false)`, tenant)
	smoke := func(version string, row object) []string {
		return []string{"smoke", "--tenant-id", tenant, "--expected-cas-version", version, "--input", controlFile(t, row)}
	}
	reject := func(args ...string) {
		t.Helper()
		d.operatorCommand(false, "", append([]string{spaceCommand}, args...)...)
	}
	reject(observationStart(tenant, "0")...)
	for k, v := range (object{"tenant_id": uuid.NewString(), "observed_at": "2026-01-02T00:00:00Z", "environment": "dev", "checks": object{}, "evidence_references": object{}}) {
		invalid := smokeEvidence(tenant, actor)
		invalid[k] = v
		reject(smoke("0", invalid)...)
	}
	failed := smokeEvidence(tenant, actor)
	failed["checks"].(object)["upload"] = false
	d.controlCommand(smoke("0", failed)...)
	reject(observationStart(tenant, "1")...)
	passed := d.controlCommand(smoke("1", smokeEvidence(tenant, actor))...)
	if passed["smoke_results"].(object)["observed_at"] != "2026-01-03T09:00:00.100000+08:00" {
		t.Fatal(passed)
	}
	reject(append(observationStart(tenant, "2"), "--observed-at", "2026-01-06T00:00:00Z")...)
	r := d.controlCommand(observationStart(tenant, "2")...)
	if r["phase"] != "observing" {
		t.Fatal(r)
	}
	finish := []string{"observe", "--tenant-id", tenant, "--expected-cas-version", "3", "--observed-at"}
	reject(append(finish, "2026-01-05T23:59:59Z")...)
	r = d.controlCommand(append(finish, "2026-01-06T00:00:00Z")...)
	if r["phase"] != "ready_for_cleanup" || r["cas_version"] != float64(4) {
		t.Fatal(r)
	}
	pause := []string{"rollback", "--tenant-id", tenant, "--expected-cas-version", "4", "--at", "2026-01-07T00:00:00Z"}
	pgtest.Exec(t, db, `UPDATE knowledge_fs_workspace_cutover_ledgers SET irreversible_cleanup_at=now() WHERE tenant_id=$1`, tenant)
	reject(pause...)
	pgtest.Exec(t, db, `UPDATE knowledge_fs_workspace_cutover_ledgers SET irreversible_cleanup_at=NULL,rollback_cutoff_at=now()-interval '1 second' WHERE tenant_id=$1`, tenant)
	reject(pause...)
	pgtest.Exec(t, db, `UPDATE knowledge_fs_workspace_cutover_ledgers SET rollback_cutoff_at=now()+interval '1 day' WHERE tenant_id=$1`, tenant)
	r = d.controlCommand(pause...)
	state := r["feature_state"].(object)
	if r["phase"] != "frozen" || r["cas_version"] != float64(5) || r["remote_activation_id"] != "immutable" || r["rolled_back_at"] == nil ||
		state["product_routes_enabled"] != false || state["legacy_acl_read_only"] != true || state["capability_v2_enabled"] != true || state["integrated_mode_enabled"] != true {
		t.Fatal(r)
	}
	reject(pause...)
}
