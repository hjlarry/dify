package control

import (
	"encoding/json"
	"errors"
	"slices"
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

type CleanupApprovalInput struct {
	CleanupPlan
	Actor   string    `json:"approved_by_account_id"`
	At      time.Time `json:"approved_at"`
	Expires time.Time `json:"approval_expires_at"`
}

func (in CleanupApprovalInput) ApprovalReasons(requester string, now time.Time) []string {
	var reasons []string
	if in.Actor == requester {
		reasons = append(reasons, "cleanup requires a distinct approver")
	}
	if in.At.After(now) {
		reasons = append(reasons, "cleanup approval cannot be future-dated")
	}
	if !in.Expires.After(now) || !in.Expires.After(in.At) {
		reasons = append(reasons, "cleanup approval must be currently valid")
	}
	if in.Expires.Sub(in.At) > 24*time.Hour {
		reasons = append(reasons, "cleanup approval lifetime exceeds 24 hours")
	}
	return reasons
}

type CleanupStartInput struct {
	CleanupPlan
	Actor string    `json:"started_by_account_id"`
	At    time.Time `json:"started_at"`
}

type CleanupCompletionEvidenceInput struct {
	CleanupPlan
	Bundle   string          `json:"migration_bundle_digest"`
	Actor    string          `json:"completed_by_account_id"`
	At       time.Time       `json:"completed_at"`
	Evidence json.RawMessage `json:"-"`
}

func (in *CleanupCompletionEvidenceInput) UnmarshalJSON(raw []byte) error {
	type data CleanupCompletionEvidenceInput
	if err := json.Unmarshal(raw, (*data)(in)); err != nil {
		return err
	}
	in.Evidence = slices.Clone(raw)
	return nil
}

func (in CleanupCompletionEvidenceInput) validate() error {
	if in.Bundle != in.Digest {
		return errors.New("cleanup completion bundle digest must match the approved plan")
	}
	return nil
}
