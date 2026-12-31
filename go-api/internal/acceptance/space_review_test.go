package acceptance_test

import (
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestSpaceReview(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	tenant, owner, actor := uuid.NewString(), uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, db, "INSERT INTO tenants(id,name) VALUES($1,'Legacy')", tenant)
	in := migrationInventory(tenant, owner)
	spaces := in["spaces"].([]object)
	first, second := spaces[0]["knowledge_space_id"].(string), spaces[1]["knowledge_space_id"].(string)
	file := controlFile(t, in)
	d.controlCommand("inventory", "--input", file, "--apply")
	d.controlCommand("backfill", "--input", file, "--apply")
	const stamp = "2026-01-02T08:00:00.123+08:00"
	review := func(action, key, account string, ok bool) object {
		t.Helper()
		flag := "--issue-key"
		if strings.HasPrefix(action, "shadow") {
			flag = "--diff-key"
		}
		args := []string{action, "--tenant-id", tenant, flag, key, "--account-id", account, "--at", stamp}
		if !ok {
			d.operatorCommand(false, "", append([]string{spaceCommand}, args...)...)
			return nil
		}
		return d.controlCommand(args...)
	}
	review("issue-approve", "owner:"+second, actor, false)
	review("issue-resolve", "unknown-access:"+second, actor, false)
	review("issue-approve", "subject:"+first+":guest", actor, true)
	review("issue-approve", "unknown-access:"+second, actor, true)
	r := review("issue-resolve", "owner:"+second, actor, true)
	if r["open_issues"] != float64(0) {
		t.Fatal(r)
	}
	r = review("issue-approve", "subject:"+first+":guest", owner, true)
	for _, item := range r["issues"].([]any) {
		row := item.(object)
		field := "approved"
		if row["status"] == "resolved" {
			field = "resolved"
		}
		if row[field+"_by_account_id"] != actor || row[field+"_at"] != "2026-01-02T00:00:00.123000+00:00" {
			t.Fatal(row)
		}
	}
	if r = d.controlCommand("backfill", "--input", file, "--apply"); r["phase"] != "backfill" || r["open_issues"] != float64(0) {
		t.Fatal(r)
	}
	start := []string{"shadow-start", "--tenant-id", tenant, "--expected-cas-version", "1", "--at", stamp}
	blocked := func(version, at string) {
		args := append([]string{}, start...)
		args[4], args[6] = version, at
		d.operatorCommand(false, "", append([]string{spaceCommand}, args...)...)
	}
	blocked("0", stamp)
	blocked("1", "2098-01-02T00:00:00Z")
	blocked("1", "2025-01-01T00:00:00")
	if r = d.controlCommand(start...); r["phase"] != "shadow" || r["cas_version"] != float64(2) {
		t.Fatal(r)
	}
	d.operatorCommand(false, "", spaceCommand, "backfill", "--input", file, "--apply")
	blocked("1", stamp)
	for _, kind := range []string{"tightened", "unknown", "expanded"} {
		pgtest.Exec(t, db, `INSERT INTO knowledge_fs_shadow_authorization_diffs(tenant_id,ledger_id,diff_key,principal,dify_allowed,decision,reason,observed_revision,status,current_evidence_digest,last_observed_at)
 SELECT tenant_id,id,$2,'guest',$3,$2,'test','{}','open','evidence',now() FROM knowledge_fs_workspace_cutover_ledgers WHERE tenant_id=$1`, tenant, kind, kind == "expanded")
	}
	review("shadow-approve", "expanded", actor, false)
	review("shadow-resolve", "expanded", actor, false)
	review("shadow-resolve", "unknown", actor, false)
	review("shadow-approve", "unknown", actor, true)
	review("shadow-approve", "unknown", owner, true)
	review("shadow-approve", "tightened", actor, true)
	review("shadow-resolve", "tightened", actor, true)
	r = review("shadow-resolve", "tightened", owner, true)
	if r["open_shadow_diffs"] != float64(1) {
		t.Fatal(r)
	}
	for _, item := range r["shadow_diffs"].([]any) {
		row := item.(object)
		versions := map[string]float64{"expanded": 0, "unknown": 1, "tightened": 2}
		if row["row_version"] != versions[row["decision"].(string)] {
			t.Fatal(row)
		}
	}
}

func dependencyRows() []object {
	return []object{
		{"dependency_key": "snap", "kind": "permission_snapshot", "table_name": "legacy_permissions", "column_name": "account_id", "active_rows": 3, "migrated_rows": 2},
		{"dependency_key": "fk", "kind": "foreign_key", "table_name": "legacy_sessions", "column_name": "account_id", "constraint_name": "sessions_owner", "active_rows": 7, "migrated_rows": 8},
	}
}

func dashboardArgs(t *testing.T, tenant, version string, items ...object) []string {
	t.Helper()
	args := []string{"legacy-dashboard", "--tenant-id", tenant, "--checked-at", "2026-01-02T00:00:00+00:00", "--input", controlFile(t, items...)}
	if version != "" {
		args = append(args, "--apply", "--expected-cas-version", version)
	}
	return args
}

func TestSpaceDependencyDashboard(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	tenant := uuid.NewString()
	d.setupShadow(tenant)
	deps := dependencyRows()
	r := d.controlCommand(dashboardArgs(t, tenant, "", deps...)...)
	if r["active_rows"] != float64(10) || r["ready"] != false || r["permission_snapshot_dependencies"] != float64(1) || r["foreign_key_dependencies"] != float64(1) {
		t.Fatal(r)
	}
	r = d.controlCommand(dashboardArgs(t, tenant, "2", deps...)...)
	if r["applied"] != true || r["ready"] != false {
		t.Fatal(r)
	}
	d.operatorCommand(false, "", spaceCommand, "legacy-check", "--tenant-id", tenant)
	d.operatorCommand(false, "", append([]string{spaceCommand}, dashboardArgs(t, tenant, "2")...)...)
	deps[0]["active_rows"] = 0
	d.controlCommand(dashboardArgs(t, tenant, "3", deps...)...)
	r = d.controlCommand("status", "--tenant-id", tenant)
	if r["open_issues"] != float64(1) || r["cas_version"] != float64(4) {
		t.Fatal(r)
	}
	r = d.controlCommand(dashboardArgs(t, tenant, "4")...)
	if r["ready"] != true || len(r["dependencies"].([]any)) != 0 {
		t.Fatal(r)
	}
	r = d.controlCommand("legacy-check", "--tenant-id", tenant)
	if r["passed"] != true {
		t.Fatal(r)
	}
	for _, it := range r["status"].(object)["issues"].([]any) {
		row := it.(object)
		if row["status"] != "resolved" || row["resolved_by_account_id"] != tenant {
			t.Fatal(row)
		}
	}
}
