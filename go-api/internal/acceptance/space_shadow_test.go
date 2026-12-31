package acceptance_test

import (
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func shadowWatermark(epoch int) object {
	return object{"membership_epoch": epoch, "space_acl_epoch": 3, "external_access_epoch": 1, "content_policy_revision": 4}
}

func (d *deployment) setupShadow(tenant string) {
	d.T.Helper()
	file := controlFile(d.T, object{"tenant_id": tenant, "spaces": []any{}, "source_revision_watermark": shadowWatermark(5), "task_watermark": 4})
	d.controlCommand("inventory", "--input", file, "--apply")
	d.controlCommand("backfill", "--input", file, "--apply")
	d.controlCommand("shadow-start", "--tenant-id", tenant, "--expected-cas-version", "1", "--at", "2026-01-01T00:00:00Z")
}

func shadowObservation(tenant, key string, legacy any, allowed bool) object {
	return object{"schema_version": "knowledge-fs-p8-shadow-observation/v1", "tenant_id": tenant, "diff_key": key, "principal": "用户 <operator>", "legacy_allowed": legacy, "dify_allowed": allowed,
		"reason": "测试授权 🔍", "observed_revision": shadowWatermark(8), "observed_at": "2026-01-01T09:00:00.123+08:00", "producer": "dify-shadow-authorizer"}
}

func shadowBatch(tenant string) []object {
	return []object{
		shadowObservation(tenant, "match", true, true),
		shadowObservation(tenant, "unknown", nil, true),
		shadowObservation(tenant, "expanded", false, true),
		shadowObservation(tenant, "tightened", true, false),
	}
}

func TestSpaceShadowReport(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	tenant := uuid.NewString()
	d.setupShadow(tenant)
	reject := func(rows ...object) {
		t.Helper()
		d.operatorCommand(false, "", spaceCommand, "shadow-report", "--apply", "--input", controlFile(t, rows...))
	}
	rows := shadowBatch(tenant)
	reject(rows[0], shadowObservation(uuid.NewString(), "other", true, false))
	for field, invalid := range (object{"producer": "untrusted", "observed_at": "2025-12-31T23:59:59Z", "observed_revision": shadowWatermark(4)}) {
		v := shadowObservation(tenant, "other", true, false)
		v[field] = invalid
		reject(rows[0], v)
	}
	args := []string{"shadow-report", "--input", controlFile(t, rows...)}
	r := d.controlCommand(args...)
	if r["open_diffs"] != float64(3) || r["applied"] != false || r["recorded"] != float64(4) {
		t.Fatal(r)
	}
	for _, n := range []float64{0, 4} {
		r = d.controlCommand(append(args, "--apply")...)
		if r["matches"] != float64(1) || r["unknown"] != float64(1) || r["tightened"] != float64(1) || r["expanded"] != float64(1) || r["open_diffs"] != float64(3) || r["replayed"] != n {
			t.Fatal(r)
		}
	}
	status := d.controlCommand("status", "--tenant-id", tenant)
	if len(status["shadow_observations"].([]any)) != 4 || len(status["shadow_diffs"].([]any)) != 4 {
		t.Fatal(status)
	}
	if row := status["shadow_diffs"].([]any)[1].(object); row["decision"] != "unknown" || row["dify_allowed"] != false {
		t.Fatal(row)
	}
	safe := shadowObservation(tenant, "expanded", false, false)
	safe["observed_revision"] = shadowWatermark(7)
	reject(safe)
	safe["observed_revision"] = shadowWatermark(9)
	reject(safe, shadowObservation(tenant, "match", false, true))
	r = d.controlCommand("shadow-report", "--input", controlFile(t, safe, shadowObservation(tenant, "unknown", true, false)), "--apply")
	if r["open_diffs"] != float64(1) || r["recorded"] != float64(2) {
		t.Fatal(r)
	}
	status = d.controlCommand("status", "--tenant-id", tenant)
	if len(status["shadow_observations"].([]any)) != 6 || len(status["shadow_diffs"].([]any)) != 4 {
		t.Fatal(status)
	}
}

func shadowCompletion(tenant, actor string, zero bool) object {
	r := object{"schema_version": "knowledge-fs-p8-shadow-completion/v1", "tenant_id": tenant, "expected_cas_version": 2,
		"producer": "dify-shadow-authorizer", "completed_by_operator": "knowledge-fs-cutover", "completed_by_account_id": actor,
		"completed_at": "2026-01-01T02:10:00.1234Z", "traffic_zero": zero}
	if zero {
		r["traffic_zero_evidence"] = object{"source": "流量日志", "counter": 9007199254740993, "ratio": 0.01}
	} else {
		r["window_started_at"] = "2026-01-01T00:01:00Z"
		r["window_ended_at"] = "2026-01-01T02:00:00Z"
	}
	return r
}

func TestSpaceShadowCompletion(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	for _, zero := range []bool{false, true} {
		tenant, actor := uuid.NewString(), uuid.NewString()
		d.setupShadow(tenant)
		batch := shadowBatch(tenant)
		batch[2]["observed_revision"].(object)["space_acl_epoch"] = 7
		if !zero {
			d.controlCommand("shadow-report", "--input", controlFile(t, batch...), "--apply")
		}
		reject := func(rows ...object) {
			t.Helper()
			d.operatorCommand(false, "", spaceCommand, "shadow-complete", "--input", controlFile(t, rows...), "--apply")
		}
		in := shadowCompletion(tenant, actor, zero)
		reject(shadowCompletion(tenant, actor, !zero))
		reject(in, in)
		for key, v := range (object{"completed_by_operator": "other", "expected_cas_version": 1, "window_ended_at": "2026-01-01T01:00:00Z", "completed_at": "2025-01-01T03:00:00Z"}) {
			invalid := shadowCompletion(tenant, actor, zero)
			invalid[key] = v
			reject(invalid)
		}
		args := []string{"shadow-complete", "--input", controlFile(t, in)}
		r := d.controlCommand(args...)
		if r["replayed"] != false || r["applied"] != false || r["traffic_zero"] != zero {
			t.Fatal(r)
		}
		if zero {
			if r["observation_count"] != float64(0) || r["latest_observed_revision"] != nil {
				t.Fatal(r)
			}
		} else if r["observation_count"] != float64(4) || r["latest_observed_revision"].(object)["space_acl_epoch"] != float64(7) {
			t.Fatal(r)
		}
		for _, replay := range []bool{false, true} {
			got := d.controlCommand(append(args, "--apply")...)
			if got["replayed"] != replay || got["evidence_digest"] != r["evidence_digest"] {
				t.Fatal(got)
			}
		}
		if !zero {
			got := d.controlCommand("shadow-report", "--input", controlFile(t, batch...), "--apply")
			if got["replayed"] != float64(4) {
				t.Fatal(got)
			}
		}
		d.operatorCommand(false, "", spaceCommand, "shadow-report", "--input", controlFile(t, shadowObservation(tenant, "new", true, true)), "--apply")
		in["completed_by_account_id"] = uuid.NewString()
		reject(in)
		status := d.controlCommand("status", "--tenant-id", tenant)
		if status["cas_version"] != float64(3) || status["shadow_evidence_digest"] != r["evidence_digest"] {
			t.Fatal(status)
		}
	}
}
