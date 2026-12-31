package control

import (
	"strings"
	"time"
)

// Cleanup attestation timestamps use UTC Z, unlike the offset timestamps
// of the workspace cutover status. Nested operator evidence is verbatim.
func CleanupTime(stamp time.Time) any {
	if stamp.IsZero() {
		return nil
	}
	return strings.TrimSuffix(isoTimestamp(stamp.UTC()), "+00:00") + "Z"
}

func CleanupStatus(row Record, irreversible time.Time) (Record, error) {
	delete(row, "id")
	delete(row, "ledger_id")
	delete(row, "created_at")
	delete(row, "updated_at")
	for k, v := range row {
		if text, ok := v.(string); ok && strings.HasSuffix(k, "_at") {
			stamp, err := time.Parse("2006-01-02T15:04:05", text)
			if err != nil {
				return nil, err
			}
			row[k] = CleanupTime(stamp)
		}
	}
	row["irreversible_cleanup_at"] = CleanupTime(irreversible)
	row["destructive_actions_executed"] = row["status"] == "completed"
	row["operator_attested_evidence"] = true
	return row, nil
}
