package acceptance_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func controlFile(t *testing.T, items ...object) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "records.jsonl")
	var buf strings.Builder
	enc := json.NewEncoder(&buf)
	for _, item := range items {
		buf.WriteString("\n")
		if err := enc.Encode(item); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(path, []byte(buf.String()), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func migrationInventory(tenant, owner string) object {
	perms := []object{{"subject_id": "guest", "role": "viewer"}, {"subject_id": "owner", "role": "owner", "account_id": owner}}
	tasks := []object{}
	for _, state := range []string{"queued", "running", "paused", "failed", "completed", "canceled"} {
		tasks = append(tasks, object{"task_id": state, "subject_id": "owner", "account_id": owner, "state": state, "expires_at": "2030-01-01T00:00:00"})
	}
	tasks = append(tasks, object{"task_id": "unmapped", "subject_id": "dify-workspace:legacy", "account_id": owner, "state": "queued"})
	space := object{"knowledge_space_id": uuid.NewString(), "knowledge_space_revision": "10", "provisioning_key": "space", "owner_subject_id": "owner", "owner_account_id": owner, "visibility": "only_me", "external_access_enabled": "false", "permissions": perms, "legacy_api_keys": []object{{"key_id": "key-id", "prefix": "kfs", "last4": "1234"}}, "tasks": tasks, "orphan_resource_ids": []string{"orphan"}}
	other := object{"knowledge_space_id": uuid.NewString(), "knowledge_space_revision": 1, "provisioning_key": "other", "owner_subject_id": "missing", "visibility": "unknown"}
	return object{"tenant_id": tenant, "source_revision_watermark": object{"membership_epoch": 9007199254740993, "space_acl_epoch": "3", "external_access_epoch": 2, "content_policy_revision": 0}, "task_watermark": 7, "spaces": []object{space, other}}
}

func TestSpaceInventory(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	tenant, owner := uuid.NewString(), uuid.NewString()
	valid := migrationInventory(tenant, owner)
	invalid := migrationInventory(uuid.NewString(), owner)
	invalid["spaces"].([]object)[0]["raw_key"] = "never-echo-credential"
	raw := d.operatorCommand(false, "", spaceCommand, "inventory", "--input", controlFile(t, valid, invalid), "--apply")
	if !strings.Contains(raw, "line 4") || strings.Contains(raw, "never-echo-credential") {
		t.Fatal(raw)
	}
	args := []string{"inventory", "--input", controlFile(t, valid)}
	r := d.controlCommand(args...)
	counts := r["tasks_by_disposition"].(object)
	if r["applied"] != false || r["unresolved_subjects"] != float64(2) || r["permissions"] != float64(2) || r["legacy_keys_requiring_rotation"] != float64(1) || r["unknown_external_access"] != float64(1) || counts["isolate"] != float64(1) || counts["migratable"] != float64(1) || counts["wait_for_completion"] != float64(2) || counts["cancel"] != float64(3) {
		t.Fatal(r)
	}
	d.operatorCommand(false, "", spaceCommand, "status", "--tenant-id", tenant)
	for _, replay := range []bool{false, true} {
		got := d.controlCommand(append(args, "--apply")...)
		if got["replayed"] != replay || got["applied"] != true {
			t.Fatal(got)
		}
	}
	valid["task_watermark"] = 8
	d.operatorCommand(false, "", spaceCommand, "inventory", "--apply", "--input", controlFile(t, valid))
	valid["task_watermark"] = 7
	valid["source_revision_watermark"].(object)["membership_epoch"] = 9007199254740992
	d.operatorCommand(false, "", spaceCommand, "inventory", "--apply", "--input", controlFile(t, valid))
	var version int
	var membership int64
	if err := db.QueryRow(t.Context(), `SELECT cas_version, (source_revision_watermark->>'membership_epoch')::bigint FROM knowledge_fs_workspace_cutover_ledgers WHERE tenant_id=$1 AND source_task_watermark=7`, tenant).Scan(&version, &membership); err != nil || version != 0 || membership != 9007199254740993 {
		t.Fatal(version, membership, err)
	}
}

func TestSpaceBackfill(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	tenant, owner := uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, db, "INSERT INTO tenants(id,name) VALUES($1,'Legacy')", tenant)
	in := migrationInventory(tenant, owner)
	file := controlFile(t, in)
	args := []string{"backfill", "--input", file}
	dry := d.controlCommand(args...)
	if dry["permissions_granted"] != float64(2) || dry["open_issues"] != float64(3) || dry["quarantined"] != float64(10) || dry["applied"] != false {
		t.Fatal(dry)
	}
	d.operatorCommand(false, "", spaceCommand, "backfill", "--input", file, "--apply")
	d.controlCommand("inventory", "--input", file, "--apply")
	for _, added := range []float64{1, 0} {
		r := d.controlCommand(append(args, "--apply")...)
		if r["control_spaces_registered"] != added || r["permissions_granted"] != added || r["quarantined"] != dry["quarantined"] || r["open_issues"] != dry["open_issues"] || r["phase"] != "inventory" {
			t.Fatal(r)
		}
	}
	status := d.controlCommand("status", "--tenant-id", tenant)
	if status["open_issues"] != float64(3) || status["quarantine_count"] != float64(11) || status["unresolved_cutover_quarantine"] != float64(10) {
		t.Fatal(status)
	}
	one := in["spaces"].([]object)[0]
	one["knowledge_space_revision"] = 9
	one["visibility"] = "all_members"
	one["external_access_enabled"] = true
	if r := d.controlCommand("backfill", "--input", controlFile(t, in), "--apply"); r["open_issues"] != float64(4) {
		t.Fatal(r)
	}
	var allowed bool
	if err := db.QueryRow(t.Context(), `SELECT p.workflow_enabled FROM knowledge_fs_external_access_policies p JOIN knowledge_fs_control_spaces c ON c.id=p.control_space_id WHERE p.tenant_id=$1 AND c.knowledge_space_revision=10 AND c.visibility='only_me' AND c.resource_version=0`, tenant).Scan(&allowed); err != nil || allowed {
		t.Fatal(allowed, err)
	}
	one["knowledge_space_revision"] = 11
	actor := uuid.NewString()
	one["permissions"] = []object{{"subject_id": "tester", "account_id": actor, "role": "viewer"}}
	if r := d.controlCommand("backfill", "--input", controlFile(t, in), "--apply"); r["permissions_granted"] != float64(1) || r["open_issues"] != float64(4) {
		t.Fatal(r)
	}
	pgtest.Exec(t, db, "UPDATE knowledge_fs_control_space_permissions SET status='revoked',revoked_at=now() WHERE tenant_id=$1 AND account_id=$2", tenant, actor)
	one["permissions"].([]object)[0]["role"] = "editor"
	if r := d.controlCommand("backfill", "--input", controlFile(t, in), "--apply"); r["permissions_granted"] != float64(0) {
		t.Fatal(r)
	}
	var membership int64
	if err := db.QueryRow(t.Context(), `SELECT a.membership_epoch FROM knowledge_fs_control_spaces c
 JOIN knowledge_fs_external_access_policies p ON p.control_space_id=c.id
 JOIN knowledge_fs_authorization_revisions a ON a.control_space_id=c.id
 JOIN knowledge_fs_control_space_permissions g ON g.control_space_id=c.id
 WHERE c.tenant_id=$1 AND g.account_id=$2 AND c.knowledge_space_revision=11 AND c.visibility='all_team_members'
 AND c.resource_version=1 AND p.revision=1 AND p.agent_enabled AND p.service_api_enabled AND p.workflow_enabled AND NOT p.mcp_enabled
 AND g.status='revoked' AND g.role='editor' AND g.revision=1`, tenant, actor).Scan(&membership); err != nil || membership != 9007199254740993 {
		t.Fatal(membership, err)
	}
}
