package acceptance_test

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain/control"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestSpaceCleanupStatus(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	tenant, req := uuid.NewString(), uuid.NewString()
	d.setupShadow(tenant)
	status := func() object { return d.controlCommand("cleanup-status", "--tenant-id", tenant, "--request-id", req) }
	d.operatorCommand(false, "", spaceCommand, "cleanup-status", "--tenant-id", tenant, "--request-id", req)
	pgtest.Exec(t, db, `INSERT INTO knowledge_fs_cleanup_authorizations(tenant_id,ledger_id,request_id,plan_schema_version,plan_digest,targets,
 readiness_evidence,requested_by_account_id,requested_at,readiness_ledger_cas_version)
 SELECT tenant_id,id,$2,'knowledge-fs-p9-cleanup/v1','digest','[]','{"observed_at":"2026-01-01T09:00:00+08:00"}',
 gen_random_uuid(),'2026-01-01T01:02:03.004',cas_version FROM knowledge_fs_workspace_cutover_ledgers WHERE tenant_id=$1`, tenant, req)
	got := status()
	if got["status"] != "requested" || got["destructive_actions_executed"] != false || got["irreversible_cleanup_at"] != nil || got["requested_at"] != "2026-01-01T01:02:03.004000Z" || got["readiness_evidence"].(object)["observed_at"] != "2026-01-01T09:00:00+08:00" || got["ledger_id"] != nil {
		t.Fatal(got)
	}
	d.operatorCommand(false, "", spaceCommand, "cleanup-status", "--tenant-id", uuid.NewString(), "--request-id", req)
}

func (d *deployment) readyForCleanup(tenant string) {
	t := d.T
	t.Helper()
	actor, anchor := uuid.NewString(), uuid.NewString()
	source := control.Watermark{Membership: 5, SpaceACL: 3, External: 1, Policy: 4}
	final := source
	final.Membership = 9
	f, err := domain.WorkspaceCutover(tenant, anchor, domain.FreezeWorkspace, 5, source, 4)
	if err != nil {
		t.Fatal(err)
	}
	a, err := domain.WorkspaceCutover(tenant, anchor, domain.ActivateWorkspace, 7, final, 8)
	if err != nil {
		t.Fatal(err)
	}
	smoke, _ := json.Marshal(smokeEvidence(tenant, actor))
	initial, _ := json.Marshal(shadowWatermark(5))
	delta, _ := json.Marshal(shadowWatermark(9))
	_, err = d.Storage.PG.Exec(t.Context(), `INSERT INTO knowledge_fs_workspace_cutover_ledgers (
 tenant_id,phase,cas_version,source_revision_watermark,final_revision_watermark,applied_revision_watermark,
 source_task_watermark,final_task_watermark,applied_task_watermark,
 freeze_at,cutover_at,rollback_cutoff_at,observation_started_at,observation_window_ends_at,maximum_task_expires_at,observation_completed_at,
 product_routes_enabled,capability_v2_enabled,integrated_mode_enabled,legacy_acl_read_only,smoke_results,legacy_dependency_ready,legacy_dependency_checked_at,
 remote_freeze_id,remote_freeze_revision,remote_freeze_digest,remote_freeze_task_watermark,remote_freeze_control_space_id,remote_freeze_frozen_at,remote_freeze_updated_at,remote_freeze_acknowledged_at,remote_freeze_applied,remote_freeze_replayed,
 remote_activation_id,remote_activation_revision,remote_activation_digest,remote_activation_control_space_id,remote_activation_activated_at,remote_activation_updated_at,remote_activation_acknowledged_at,remote_activation_applied,remote_activation_replayed)
 VALUES ($1,'ready_for_cleanup',9,$2,$3,$3,4,8,8,'2026-01-02','2026-01-03','2026-01-04','2026-01-04','2026-01-05','2026-01-05','2026-01-06',
 true,true,true,true,$4,true,'2026-01-02',
 $5,5,$6,4,$7,'2026-01-02','2026-01-02','2026-01-02',true,false,
 $8,7,$9,$7,'2026-01-03','2026-01-03','2026-01-03',true,false)`, tenant, initial, delta, smoke, f.Trace, f.Digest, anchor, a.Trace, a.Digest)
	if err != nil {
		t.Fatal(err)
	}
}

func cleanupRequest(tenant, request, actor string, others ...string) object {
	ids := append([]string{tenant}, others...)
	slices.Sort(ids)
	raw, _ := json.Marshal(ids)
	return object{
		"schema_version": "knowledge-fs-p9-cleanup/v1", "tenant_id": tenant, "request_id": request, "expected_cas_version": 9, "plan_digest": "sha256:" + strings.Repeat("a", 64),
		"targets":                  []string{"legacy_snapshot_foreign_keys", "legacy_acl_routes", "legacy_acl_schema", "legacy_api_key_schema", "legacy_v1_auth", "raw_list_create_proxy"},
		"expected_workspace_count": len(ids), "workspace_tenant_ids": ids, "workspace_cohort_digest": fmt.Sprintf("sha256:%x", sha256.Sum256(raw)),
		"workspace_inventory_reference": "manifest", "evidence_environment": "production", "observed_at": "2026-01-09T00:00:00Z", "requested_at": "2026-01-09T01:00:00Z",
		"legacy_route_zero_window_started_at": "2026-01-05T00:00:00Z", "legacy_route_zero_window_ends_at": "2026-01-09T00:00:00Z", "rollback_window_seconds": 259200,
		"legacy_route_calls": 0, "legacy_access_route_calls": 0, "legacy_member_route_calls": 0, "legacy_api_key_route_calls": 0, "legacy_route_metric_reference": "route-metrics",
		"maximum_token_expires_at": "2026-01-08T00:00:00Z", "backup_reference": "backup", "backup_verified_at": "2026-01-07T00:00:00Z",
		"restore_drill_reference": "restore", "restore_drill_verified_at": "2026-01-08T00:00:00Z", "change_window_approval_reference": "change", "requested_by_account_id": actor,
	}
}

func TestSpaceCleanupRequest(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	tenant, other, request, actor := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	d.readyForCleanup(tenant)
	d.readyForCleanup(other)
	reject := func(v object) {
		t.Helper()
		d.operatorCommand(false, "", spaceCommand, "cleanup-request", "--input", controlFile(t, v), "--apply")
	}
	missing := cleanupRequest(tenant, request, actor)
	r := d.controlCommand("cleanup-request", "--input", controlFile(t, missing))
	if r["ready"] != false || len(r["reasons"].([]any)) != 3 {
		t.Fatal(r)
	}
	reject(missing)
	bad := cleanupRequest(tenant, request, actor, other)
	bad["targets"].([]string)[1] = "legacy_acl_schema"
	reject(bad)
	data := cleanupRequest(tenant, request, actor, other)
	args := []string{"cleanup-request", "--input", controlFile(t, data)}
	pgtest.Exec(t, db, "UPDATE knowledge_fs_workspace_cutover_ledgers SET remote_activation_id='stale' WHERE tenant_id=$1", other)
	r = d.controlCommand(args...)
	reasons := r["reasons"].([]any)
	if r["ready"] != false || len(reasons) != 1 || reasons[0] != "Workspace "+other+": remote Workspace activation evidence is incomplete or inconsistent" {
		t.Fatal(r)
	}
	reject(data)
	pgtest.Exec(t, db, "DELETE FROM knowledge_fs_workspace_cutover_ledgers WHERE tenant_id=$1", other)
	d.readyForCleanup(other)
	r = d.controlCommand(args...)
	if r["ready"] != true || r["status"] != "dry_run" {
		t.Fatal(r)
	}
	for _, replay := range []bool{false, true} {
		r = d.controlCommand(append(args, "--apply")...)
		if r["ready"] != true || r["replayed"] != replay || r["status"] != "requested" {
			t.Fatal(r)
		}
	}
	data["backup_reference"] = "changed"
	reject(data)
	status := d.controlCommand("cleanup-status", "--tenant-id", tenant, "--request-id", request)
	if status["readiness_ledger_cas_version"] != float64(10) || status["readiness_evidence"].(object)["backup_reference"] != "backup" {
		t.Fatal(status)
	}
}

func cleanupApproval(in object, actor string, at time.Time) object {
	return object{"schema_version": "knowledge-fs-p9-cleanup-approval/v1", "tenant_id": in["tenant_id"], "request_id": in["request_id"],
		"plan_digest": in["plan_digest"], "expected_cas_version": 10, "approved_by_account_id": actor, "approved_at": at, "approval_expires_at": at.Add(2 * time.Hour)}
}

func TestSpaceCleanupApproval(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	tenant, other, request, actor, reviewer := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	d.readyForCleanup(tenant)
	d.readyForCleanup(other)
	requestData := cleanupRequest(tenant, request, actor, other)
	d.controlCommand("cleanup-request", "--input", controlFile(t, requestData), "--apply")
	when := time.Now().UTC().Add(-time.Minute).Truncate(time.Second)
	valid := cleanupApproval(requestData, reviewer, when)
	reject := func(input object, reason string) {
		t.Helper()
		args := []string{"cleanup-approve", "--input", controlFile(t, input)}
		got := d.controlCommand(args...)
		if got["approvable"] != false || !strings.Contains(fmt.Sprint(got["reasons"]), reason) {
			t.Fatal(got)
		}
		d.operatorCommand(false, "", append([]string{spaceCommand}, append(args, "--apply")...)...)
	}
	reject(cleanupApproval(requestData, actor, when), "distinct approver")
	reject(cleanupApproval(requestData, reviewer, when.Add(-12*time.Hour)), "currently valid")
	for k, v := range (object{"expected_cas_version": 8, "approval_expires_at": when.Add(25 * time.Hour), "plan_digest": "sha256:" + strings.Repeat("1", 64)}) {
		row := cleanupApproval(requestData, reviewer, when)
		row[k] = v
		reject(row, map[string]string{"expected_cas_version": "CAS version", "approval_expires_at": "24 hours", "plan_digest": "plan digest"}[k])
	}
	pgtest.Exec(t, db, "UPDATE knowledge_fs_workspace_cutover_ledgers SET legacy_acl_read_only=false WHERE tenant_id=$1", other)
	reject(valid, "atomic cutover feature state")
	pgtest.Exec(t, db, "UPDATE knowledge_fs_workspace_cutover_ledgers SET legacy_acl_read_only=true WHERE tenant_id=$1", other)
	for _, replay := range []bool{false, true} {
		got := d.controlCommand("cleanup-approve", "--input", controlFile(t, valid), "--apply")
		if got["status"] != "approved" || got["approvable"] != true || got["replayed"] != replay {
			t.Fatal(got)
		}
	}
	valid["approved_at"] = when.Add(-time.Minute)
	d.operatorCommand(false, "", spaceCommand, "cleanup-approve", "--input", controlFile(t, valid), "--apply")
	status := d.controlCommand("cleanup-status", "--tenant-id", tenant, "--request-id", request)
	if status["approved_ledger_cas_version"] != float64(11) || status["row_version"] != float64(1) || status["approved_by_account_id"] != reviewer {
		t.Fatal(status)
	}
}

func cleanupStart(in object, actor string, at time.Time) object {
	return object{"schema_version": "knowledge-fs-p9-cleanup-start/v1", "tenant_id": in["tenant_id"], "request_id": in["request_id"], "plan_digest": in["plan_digest"], "expected_cas_version": 11,
		"started_by_account_id": actor, "started_at": at, "confirmation": "START-KNOWLEDGE-FS-IRREVERSIBLE-CLEANUP"}
}

func (d *deployment) approvedCleanup(tenant, other string, when time.Time) object {
	d.T.Helper()
	d.readyForCleanup(tenant)
	d.readyForCleanup(other)
	in := cleanupRequest(tenant, uuid.NewString(), uuid.NewString(), other)
	d.controlCommand("cleanup-request", "--input", controlFile(d.T, in), "--apply")
	approval := cleanupApproval(in, uuid.NewString(), when)
	d.controlCommand("cleanup-approve", "--input", controlFile(d.T, approval), "--apply")
	return cleanupStart(in, uuid.NewString(), when.Add(time.Second))
}

func TestSpaceCleanupStart(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	tenant, other, third := uuid.NewString(), uuid.NewString(), uuid.NewString()
	at := time.Now().UTC().Add(-time.Minute).Truncate(time.Second).Add(123456 * time.Microsecond)
	data := d.approvedCleanup(tenant, other, at)
	args := []string{"cleanup-start", "--input", controlFile(t, data)}
	apply := append(args, "--apply", "--acknowledge-irreversible")
	reject := func() {
		t.Helper()
		d.operatorCommand(false, "", append([]string{spaceCommand}, apply...)...)
	}
	d.operatorCommand(false, "", spaceCommand, "cleanup-start", "--input", args[2], "--apply")
	d.readyForCleanup(third)
	if r := d.controlCommand(args...); r["startable"] != false {
		t.Fatal(r)
	}
	reject()
	pgtest.Exec(t, db, "DELETE FROM knowledge_fs_workspace_cutover_ledgers WHERE tenant_id=$1", third)
	if r := d.controlCommand(args...); r["startable"] != true || r["irreversible_cleanup_at"] != nil {
		t.Fatal(r)
	}
	pgtest.Exec(t, db, "ALTER TABLE knowledge_fs_cleanup_authorizations ADD CONSTRAINT stop_start CHECK(status<>'started')")
	reject()
	pgtest.Exec(t, db, "ALTER TABLE knowledge_fs_cleanup_authorizations DROP CONSTRAINT stop_start")
	var unfenced int
	if err := db.QueryRow(t.Context(), "SELECT count(*) FROM knowledge_fs_workspace_cutover_ledgers WHERE irreversible_cleanup_at IS NULL").Scan(&unfenced); err != nil || unfenced != 2 {
		t.Fatal(err, unfenced)
	}
	for _, replay := range []bool{false, true} {
		r := d.controlCommand(apply...)
		if r["replayed"] != replay || r["status"] != "started" || r["irreversible_cleanup_at"] != control.CleanupTime(at.Add(time.Second)) || r["destructive_actions_executed"] != false {
			t.Fatal(r)
		}
	}
	for id, v := range map[string]int{tenant: 12, other: 10} {
		var version int
		var actual time.Time
		if err := db.QueryRow(t.Context(), "SELECT cas_version,irreversible_cleanup_at FROM knowledge_fs_workspace_cutover_ledgers WHERE tenant_id=$1", id).Scan(&version, &actual); err != nil || version != v || !actual.Equal(at.Add(time.Second)) {
			t.Fatal(err, actual, version)
		}
	}
	data["started_by_account_id"] = uuid.NewString()
	d.operatorCommand(false, "", spaceCommand, "cleanup-start", "--input", controlFile(t, data), "--apply", "--acknowledge-irreversible")
}

func cleanupCompletion(in object, at time.Time) object {
	return object{"schema_version": "knowledge-fs-p9-cleanup-completion/v1", "tenant_id": in["tenant_id"], "request_id": in["request_id"], "expected_cas_version": 12,
		"plan_digest": in["plan_digest"], "migration_bundle_digest": in["plan_digest"], "database_engine": "postgresql", "migration_revision": "p9-reviewed",
		"archived_row_counts": object{"knowledge_space_members": 43, "knowledge_space_access_policies": 3, "knowledge_space_access_policy_members": 2, "knowledge_space_api_access": 1, "knowledge_space_api_keys": 5, "knowledge_space_permission_snapshots": 0},
		"checks":              object{"legacy_foreign_keys_remaining": 0, "legacy_tables_remaining": 0, "legacy_routes_registered": 0, "legacy_v1_auth_acceptances": 0, "raw_proxy_routes_registered": 0, "post_cleanup_smoke_passed": true, "recovery_material_verified": true},
		"archive_reference":   "archive", "catalog_verification_reference": "catalog", "route_metric_reference": "metrics", "post_cleanup_smoke_reference": "smoke", "recovery_material_reference": "backup", "completed_by_account_id": uuid.NewString(), "completed_at": at}
}

func TestSpaceCleanupCompletion(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	tenant, other := uuid.NewString(), uuid.NewString()
	when := time.Now().UTC().Add(-time.Minute).Truncate(time.Microsecond)
	start := d.approvedCleanup(tenant, other, when)
	d.controlCommand("cleanup-start", "--input", controlFile(t, start), "--apply", "--acknowledge-irreversible")
	data := cleanupCompletion(start, when.Add(time.Second*2).In(time.FixedZone("east", 8*3600)))
	args := []string{"cleanup-complete", "--input", controlFile(t, data)}
	apply := append(args, "--apply", "--acknowledge-executed")
	reject := func(in object) {
		t.Helper()
		d.operatorCommand(false, "", spaceCommand, "cleanup-complete", "--input", controlFile(t, in), "--apply", "--acknowledge-executed")
	}
	d.operatorCommand(false, "", spaceCommand, "cleanup-complete", "--input", args[2], "--apply")
	for k, v := range (object{"expected_cas_version": 11, "migration_bundle_digest": "sha256:" + strings.Repeat("b", 64), "completed_at": when}) {
		row := cleanupCompletion(start, when.Add(3*time.Second))
		row[k] = v
		reject(row)
	}
	invalid := cleanupCompletion(start, when.Add(3*time.Second))
	invalid["checks"].(object)["legacy_tables_remaining"] = 1
	reject(invalid)
	pgtest.Exec(t, db, "UPDATE knowledge_fs_workspace_cutover_ledgers SET irreversible_cleanup_at=irreversible_cleanup_at+interval '1 microsecond' WHERE tenant_id=$1", other)
	if r := d.controlCommand(args...); r["completable"] != false || !strings.Contains(fmt.Sprint(r["reasons"]), other+": irreversible cleanup fence changed") {
		t.Fatal(r)
	}
	reject(data)
	pgtest.Exec(t, db, "UPDATE knowledge_fs_workspace_cutover_ledgers SET irreversible_cleanup_at=irreversible_cleanup_at-interval '1 microsecond' WHERE tenant_id=$1", other)
	if r := d.controlCommand(args...); r["completable"] != true || r["destructive_actions_executed"] != false {
		t.Fatal(r)
	}
	for _, replay := range []bool{false, true} {
		r := d.controlCommand(apply...)
		if r["replayed"] != replay || r["status"] != "completed" || r["destructive_actions_executed"] != true {
			t.Fatal(r)
		}
	}
	data["archive_reference"] = "mutated"
	reject(data)
	status := d.controlCommand("cleanup-status", "--tenant-id", tenant, "--request-id", data["request_id"].(string))
	evidence := status["completion_evidence"].(object)
	if status["status"] != "completed" || status["row_version"] != float64(3) || status["completed_ledger_cas_version"] != float64(13) || status["destructive_actions_executed"] != true || evidence["archive_reference"] != "archive" || !strings.HasSuffix(evidence["completed_at"].(string), "+08:00") {
		t.Fatal(status)
	}
}

func TestSpaceCleanupBlockedCohort(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	tenant, other, request, actor := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	d.readyForCleanup(tenant)
	d.readyForCleanup(other)
	data := cleanupRequest(tenant, request, actor, other)
	check := func(reasons ...string) {
		t.Helper()
		file := controlFile(t, data)
		r := d.controlCommand("cleanup-request", "--input", file)
		got := r["reasons"].([]any)
		if r["ready"] != false {
			t.Fatal("allowed unsafe cleanup", r)
		}
		for _, reason := range reasons {
			if !slices.Contains(got, any(reason)) {
				t.Fatalf("missing %q in %v", reason, got)
			}
		}
		d.operatorCommand(false, "", spaceCommand, "cleanup-request", "--input", file, "--apply")
		if v := d.controlCommand("status", "--tenant-id", tenant)["cas_version"]; v != float64(9) {
			t.Fatal("failed cleanup advanced ledger", v)
		}
	}
	data["legacy_route_calls"], data["legacy_member_route_calls"], data["legacy_api_key_route_calls"], data["legacy_access_route_calls"] = 3, 1, 1, 1
	data["maximum_token_expires_at"] = "2026-01-11T00:00:00Z"
	data["requested_at"] = "2026-01-07T00:00:00Z"
	data["backup_verified_at"] = "2026-01-10T00:00:00Z"
	data["legacy_route_zero_window_ends_at"] = "2026-01-06T00:00:00Z"
	check("legacy access route calls are nonzero", "legacy member route calls are nonzero", "legacy API-key route calls are nonzero",
		"legacy route calls are nonzero", "maximum token TTL has not elapsed", "cleanup request predates its evidence observation",
		"backup or restore drill verification is future evidence", "legacy route zero window is shorter than one rollback window")
	data = cleanupRequest(tenant, request, actor, other)
	prefix := "Workspace " + other + ": "
	pgtest.Exec(t, db, `UPDATE knowledge_fs_workspace_cutover_ledgers SET
 phase='observing',observation_completed_at=NULL,rollback_cutoff_at='2026-01-12',legacy_dependency_ready=false,
 capability_v2_enabled=false,smoke_results='{}',remote_freeze_digest='stale',remote_activation_digest='stale',applied_task_watermark=7
 WHERE tenant_id=$1`, other)
	check(prefix+"workspace is not ready_for_cleanup", prefix+"production observation is not persisted as complete",
		prefix+"observation window evidence is incomplete", prefix+"maximum task TTL evidence is incomplete", prefix+"rollback cutoff has not elapsed",
		prefix+"legacy snapshot/FK dependency dashboard is not ready", prefix+"cutover smoke evidence is incomplete",
		prefix+"remote Workspace freeze evidence is incomplete or inconsistent", prefix+"remote Workspace activation evidence is incomplete or inconsistent",
		prefix+"final delta watermarks are not fully applied", prefix+"atomic cutover feature state is not fully enabled")
	pgtest.Exec(t, db, `UPDATE knowledge_fs_workspace_cutover_ledgers SET
 observation_completed_at='2026-01-10',maximum_task_expires_at='2026-01-12',observation_window_ends_at='2026-01-11',cutover_at='2026-01-06'
 WHERE tenant_id=$1`, other)
	data["expected_cas_version"] = 8
	check("cutover ledger CAS version changed", prefix+"cleanup evidence predates completed observation", prefix+"persisted observation window has not elapsed",
		prefix+"persisted maximum task TTL has not elapsed", prefix+"legacy route zero window predates cutover", prefix+"backup and restore drill must be verified after observation completion")
}
