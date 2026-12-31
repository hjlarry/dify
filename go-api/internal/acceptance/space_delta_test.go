package acceptance_test

import (
	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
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
