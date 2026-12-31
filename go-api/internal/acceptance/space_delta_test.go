package acceptance_test

import (
	"encoding/json"
	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func cutoverDelta(tenant string, version int) object {
	return object{"tenant_id": tenant, "expected_cas_version": version, "final_revision_watermark": shadowWatermark(9), "applied_revision_watermark": shadowWatermark(9), "final_task_watermark": 8, "applied_task_watermark": 8}
}

func TestSpaceFinalDelta(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	tenant := uuid.NewString()
	d.setupShadow(tenant)
	reject := func(items ...object) {
		t.Helper()
		d.operatorCommand(false, "", spaceCommand, "final-delta", "--input", controlFile(t, items...))
	}
	row := cutoverDelta(tenant, 2)
	reject(row)
	pgtest.Exec(t, db, "UPDATE knowledge_fs_workspace_cutover_ledgers SET phase='frozen',freeze_at=now() WHERE tenant_id=$1", tenant)
	reject(row, row)
	for k, v := range (object{"final_revision_watermark": shadowWatermark(4), "final_task_watermark": 3, "expected_cas_version": 1}) {
		invalid := cutoverDelta(tenant, 2)
		invalid[k] = v
		reject(invalid)
	}
	row["applied_revision_watermark"] = shadowWatermark(5)
	row["applied_task_watermark"] = 6
	got := d.controlCommand("final-delta", "--input", controlFile(t, row))
	if got["phase"] != "frozen" || got["cas_version"] != float64(3) || got["final_task_watermark"] != float64(8) || got["applied_task_watermark"] != float64(6) {
		t.Fatal(got)
	}
	reject(row)
	got = d.controlCommand("final-delta", "--input", controlFile(t, cutoverDelta(tenant, 3)))
	if got["cas_version"] != float64(4) || got["applied_task_watermark"] != float64(8) || got["applied_revision_watermark"].(object)["membership_epoch"] != float64(9) {
		t.Fatal(got)
	}
}

func (d *deployment) prepareCutover(tenant, owner, remote string) {
	d.T.Helper()
	space := object{"knowledge_space_id": remote, "knowledge_space_revision": 17, "provisioning_key": "kfs-" + tenant, "owner_subject_id": "owner", "owner_account_id": owner, "visibility": "only_me", "external_access_enabled": false}
	file := controlFile(d.T, object{"tenant_id": tenant, "source_revision_watermark": shadowWatermark(5), "task_watermark": 4, "spaces": []object{space}})
	d.controlCommand("inventory", "--input", file, "--apply")
	d.controlCommand("backfill", "--input", file, "--apply")
	d.controlCommand("shadow-start", "--tenant-id", tenant, "--expected-cas-version", "1", "--at", "2026-01-01T00:00:00Z")
	d.controlCommand("shadow-report", "--input", controlFile(d.T, shadowObservation(tenant, "owner", true, true)), "--apply")
	d.controlCommand("shadow-complete", "--input", controlFile(d.T, shadowCompletion(tenant, owner, false)), "--apply")
	d.controlCommand("legacy-dashboard", "--tenant-id", tenant, "--expected-cas-version", "3", "--checked-at", "2026-01-02T00:00:00Z", "--input", controlFile(d.T), "--apply")
}

func transitionArgs(tenant, version, action string) []string {
	args := []string{action, "--tenant-id", tenant, "--expected-cas-version", version, "--at", "2026-01-03T00:00:00Z"}
	if action == "cutover" {
		args = append(args, "--rollback-cutoff-at", "2026-01-24T00:00:00Z")
	}
	return args
}

func TestSpaceCutoverTransition(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	tenant, owner, remote := uuid.NewString(), uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, db, "INSERT INTO tenants(id,name) VALUES($1,'Legacy')", tenant)
	var freezes, activations atomic.Int32
	var freezeID, activationID atomic.Value
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var data object
		trace := r.Header.Get("X-Trace-Id")
		if trace == "" || json.NewDecoder(r.Body).Decode(&data) != nil {
			t.Error("unexpected remote call", r.URL.Path)
			w.WriteHeader(400)
			return
		}
		const ts = "2026-01-03T01:00:00Z"
		data["namespaceId"], data["updatedAt"] = tenant, ts
		var count int32
		switch r.URL.Path {
		case "/internal/dify-integration/freeze":
			count = freezes.Add(1)
			if count == 1 {
				freezeID.Store(trace)
			}
			if trace != freezeID.Load() || data["freezeId"] != trace || data["freezeRevision"] != float64(5) || data["sourceTaskWatermark"] != float64(4) {
				t.Error(data)
			}
			data["frozen"], data["frozenAt"] = true, ts
			if count == 1 {
				data["sourceTaskWatermark"] = 0
			}
		case "/internal/dify-integration/activate":
			count = activations.Add(1)
			if count == 1 {
				activationID.Store(trace)
			}
			if trace != activationID.Load() || data["activationId"] != trace || data["activationRevision"] != float64(8) {
				t.Error(data)
			}
			data["active"], data["activatedAt"] = true, ts
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(404)
			return
		}
		data["applied"], data["replayed"] = count == 1, count > 1
		if freezes.Load() == 2 && activations.Load() == 0 || activations.Load() == 1 {
			// A second writer can change the gate while the remote call is outstanding.
			_, err := db.Exec(t.Context(), `WITH target AS (SELECT id FROM knowledge_fs_workspace_cutover_ledgers WHERE tenant_id=$1 FOR UPDATE NOWAIT)
   UPDATE knowledge_fs_workspace_cutover_ledgers SET legacy_dependency_ready=false WHERE id IN (SELECT id FROM target)`, tenant)
			if err != nil {
				t.Error(err)
			}
		}
		_ = json.NewEncoder(w).Encode(data)
	}))
	defer upstream.Close()
	d.enableSpaces(upstream.URL, spaceKey(t))
	d.prepareCutover(tenant, owner, remote)
	blocked := func(v, op string) {
		t.Helper()
		d.operatorCommand(false, "", append([]string{spaceCommand}, transitionArgs(tenant, v, op)...)...)
	}
	check := func(phase string, v int) {
		t.Helper()
		got := d.controlCommand("status", "--tenant-id", tenant)
		if got["phase"] != phase || got["cas_version"] != float64(v) || got["feature_state"].(object)["product_routes_enabled"] != (phase == "cutover") {
			t.Fatal(got)
		}
	}
	restore := func() {
		pgtest.Exec(t, db, "UPDATE knowledge_fs_workspace_cutover_ledgers SET legacy_dependency_ready=true WHERE tenant_id=$1", tenant)
	}
	blocked("4", "freeze")
	blocked("4", "freeze")
	check("shadow", 4)
	restore()
	frozen := d.controlCommand(transitionArgs(tenant, "4", "freeze")...)
	if frozen["remote_freeze_replayed"] != true || frozen["remote_freeze_id"] != freezeID.Load() || frozen["remote_freeze_task_watermark"] != float64(4) {
		t.Fatal(frozen)
	}
	check("frozen", 5)
	blocked("5", "cutover")
	partial := cutoverDelta(tenant, 5)
	partial["applied_task_watermark"] = 7
	d.controlCommand("final-delta", "--input", controlFile(t, partial))
	blocked("6", "cutover")
	d.controlCommand("final-delta", "--input", controlFile(t, cutoverDelta(tenant, 6)))
	pgtest.Exec(t, db, "UPDATE knowledge_fs_workspace_cutover_ledgers SET remote_freeze_task_watermark=3 WHERE tenant_id=$1", tenant)
	blocked("7", "cutover")
	pgtest.Exec(t, db, "UPDATE knowledge_fs_workspace_cutover_ledgers SET remote_freeze_task_watermark=4 WHERE tenant_id=$1", tenant)
	blocked("7", "cutover")
	check("frozen", 7)
	restore()
	got := d.controlCommand(transitionArgs(tenant, "7", "cutover")...)
	if got["remote_activation_replayed"] != true || got["remote_activation_id"] != activationID.Load() || got["remote_activation_control_space_id"] != frozen["remote_freeze_control_space_id"] {
		t.Fatal(got)
	}
	check("cutover", 8)
	blocked("7", "cutover")
	if freezes.Load() != 3 || activations.Load() != 2 {
		t.Fatal(freezes.Load(), activations.Load())
	}
}
