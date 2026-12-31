package acceptance_test

import (
	"encoding/json"
	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"strings"
	"testing"
)

func quarantineEvidence(tenant, owner, kind, id string, proof object) object {
	return object{"schema_version": "knowledge-fs-p8-quarantine-resolution/v1", "tenant_id": tenant, "source_kind": kind, "source_id": id, "expected_row_version": 0, "resolved_by_operator": "operator", "resolved_by_account_id": owner, "resolved_at": "2026-01-02T01:00:00+01:00", "evidence": proof}
}

func TestSpaceQuarantine(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	tenant, owner, key := uuid.NewString(), uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, db, "INSERT INTO tenants(id,name) VALUES($1,'Legacy')", tenant)
	inv := migrationInventory(tenant, owner)
	file := controlFile(t, inv)
	d.controlCommand("inventory", "--input", file, "--apply")
	d.controlCommand("backfill", "--input", file, "--apply")
	var id string
	if err := db.QueryRow(t.Context(), "SELECT id::text FROM knowledge_fs_control_spaces WHERE tenant_id=$1", tenant).Scan(&id); err != nil {
		t.Fatal(err)
	}
	reject := func(items ...object) {
		t.Helper()
		d.operatorCommand(false, "", spaceCommand, "quarantine-resolve", "--apply", "--input", controlFile(t, items...))
	}
	instruction := object{"schema_version": "knowledge-fs-p8-general-resolution/v1", "reference": "ticket"}
	orphan := quarantineEvidence(tenant, owner, "orphan_resource", "orphan", instruction)
	reject(orphan, quarantineEvidence(tenant, owner, "legacy_api_key", "key-id", instruction))
	if v := d.controlCommand("quarantine-resolve", "--input", controlFile(t, orphan)); v["row_version"] != float64(0) || v["replayed"] != false {
		t.Fatal(v)
	}
	proof := object{"schema_version": "knowledge-fs-p8-credential-rotation/v1", "legacy_key_id": "key-id", "knowledge_space_id": inv["spaces"].([]object)[0]["knowledge_space_id"], "control_space_id": id, "dify_credential_id": key, "dify_credential_revision": 3, "legacy_revoked_at": "2026-01-01T23:00:00.1Z", "verification_reference": "receipt", "plaintext_migrated": false}
	rotation := quarantineEvidence(tenant, owner, "legacy_api_key", "key-id", proof)
	reject(rotation)
	pgtest.Exec(t, db, `INSERT INTO knowledge_fs_api_credentials(id,tenant_id,control_space_id,credential_hash,credential_prefix,credential_last4,principal,allowed_actions,revision) VALUES($1,$2,$3,'opaque','kfs','1234','service','[]',3)`, key, tenant, id)
	reject(rotation)
	pgtest.Exec(t, db, "UPDATE knowledge_fs_api_credentials SET credential_last4='1235',expires_at='2026-01-02' WHERE id=$1", key)
	reject(rotation)
	pgtest.Exec(t, db, "UPDATE knowledge_fs_api_credentials SET expires_at=NULL WHERE id=$1", key)
	proof["plaintext_migrated"] = true
	reject(rotation)
	proof["plaintext_migrated"] = false
	var rows = []object{orphan, rotation}
	for _, task := range [][3]string{{"queued", "migrate", "migrated"}, {"running", "wait", "failed"}, {"paused", "wait", "completed"}, {"unmapped", "isolate", "isolated"}, {"canceled", "cancel", "canceled"}} {
		rows = append(rows, quarantineEvidence(tenant, owner, "task", task[0], object{"schema_version": "knowledge-fs-p8-task-resolution/v1", "task_id": task[0], "action": task[1], "resulting_state": task[2], "final_task_watermark": 8, "verification_reference": "run-log"}))
	}
	task := rows[2]["evidence"].(object)
	task["final_task_watermark"] = 6
	reject(rows[2])
	task["final_task_watermark"] = 8
	task["action"] = "wait"
	reject(rows[2])
	task["action"] = "migrate"
	for _, replayed := range []bool{false, true} {
		out := d.run("worker", spaceCommand, "quarantine-resolve", "--input", controlFile(t, rows...), "--apply")
		lines := strings.Split(strings.TrimSpace(out), "\n")
		if len(lines) != len(rows) {
			t.Fatal(out)
		}
		for _, line := range lines {
			var report object
			if json.Unmarshal([]byte(line), &report) != nil || report["replayed"] != replayed || report["applied"] != true || report["disposition"] != "resolved" || report["row_version"] != float64(1) {
				t.Fatal(line)
			}
		}
	}
	instruction["reference"] = "replaced"
	reject(orphan)
	r := d.controlCommand("status", "--tenant-id", tenant)
	if r["unresolved_cutover_quarantine"] != float64(3) {
		t.Fatal(r)
	}
}
