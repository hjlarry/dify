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
