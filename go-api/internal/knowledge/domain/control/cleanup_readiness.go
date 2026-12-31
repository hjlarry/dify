package control

import (
	"encoding/json"
	"errors"
	"slices"
	"time"
)

type CleanupPlan struct {
	Schema  string `json:"schema_version"`
	Tenant  string `json:"tenant_id"`
	Request string `json:"request_id"`
	Version int64  `json:"expected_cas_version"`
	Digest  string `json:"plan_digest"`
}

// Keep the complete normalized operator submission, including the reference
// strings and timestamp offsets, for immutable replay checks.
type CleanupReadinessEvidenceInput struct {
	CleanupPlan
	Targets       []string        `json:"targets"`
	Count         int             `json:"expected_workspace_count"`
	Cohort        []string        `json:"workspace_tenant_ids"`
	CohortDigest  string          `json:"workspace_cohort_digest"`
	Observed      time.Time       `json:"observed_at"`
	Requested     time.Time       `json:"requested_at"`
	WindowStart   time.Time       `json:"legacy_route_zero_window_started_at"`
	WindowEnd     time.Time       `json:"legacy_route_zero_window_ends_at"`
	WindowSeconds int64           `json:"rollback_window_seconds"`
	Calls         int64           `json:"legacy_route_calls"`
	Access        int64           `json:"legacy_access_route_calls"`
	Member        int64           `json:"legacy_member_route_calls"`
	Key           int64           `json:"legacy_api_key_route_calls"`
	Expires       time.Time       `json:"maximum_token_expires_at"`
	Backup        time.Time       `json:"backup_verified_at"`
	Restore       time.Time       `json:"restore_drill_verified_at"`
	Actor         string          `json:"requested_by_account_id"`
	Evidence      json.RawMessage `json:"-"`
}

func (in *CleanupReadinessEvidenceInput) UnmarshalJSON(raw []byte) error {
	type data CleanupReadinessEvidenceInput
	if err := json.Unmarshal(raw, (*data)(in)); err != nil {
		return err
	}
	in.Evidence = slices.Clone(raw)
	return nil
}

func (in CleanupReadinessEvidenceInput) validate() error {
	// The schema fixes both the cardinality and the six admissible targets.
	seen := map[string]bool{}
	for _, name := range in.Targets {
		if seen[name] {
			return errors.New("cleanup targets must be unique")
		}
		seen[name] = true
	}
	if in.Count != len(in.Cohort) || !slices.Contains(in.Cohort, in.Tenant) {
		return errors.New("incomplete cleanup workspace cohort")
	}
	for i := 1; i < len(in.Cohort); i++ {
		if in.Cohort[i] <= in.Cohort[i-1] {
			return errors.New("cleanup workspace IDs must be unique and sorted")
		}
	}
	digest, err := EvidenceDigest(in.Cohort)
	if err != nil || digest != in.CohortDigest {
		return errors.New("cleanup workspace cohort digest mismatch")
	}
	if in.Calls < in.Access || in.Calls-in.Access < in.Member || in.Calls-in.Access-in.Member != in.Key {
		return errors.New("legacy call counts do not add up")
	}
	return nil
}

func (in CleanupReadinessEvidenceInput) CohortReasons(now time.Time, ids []string) []string {
	reasons := []string{}
	if in.Observed.After(now) || in.Requested.After(now) {
		reasons = append(reasons, "cleanup evidence cannot be future-dated")
	}
	if in.Requested.Before(in.Observed) {
		reasons = append(reasons, "cleanup request predates its evidence observation")
	}
	if in.Access != 0 {
		reasons = append(reasons, "legacy access route calls are nonzero")
	}
	if in.Member != 0 {
		reasons = append(reasons, "legacy member route calls are nonzero")
	}
	if in.Key != 0 {
		reasons = append(reasons, "legacy API-key route calls are nonzero")
	}
	if in.Calls != 0 {
		reasons = append(reasons, "legacy route calls are nonzero")
	}
	if in.WindowEnd.After(in.Observed) || in.WindowEnd.Before(in.WindowStart) {
		reasons = append(reasons, "legacy route zero window is invalid")
	} else if int64(in.WindowEnd.Sub(in.WindowStart)/time.Second) < in.WindowSeconds {
		reasons = append(reasons, "legacy route zero window is shorter than one rollback window")
	}
	if in.Expires.After(in.Observed) {
		reasons = append(reasons, "maximum token TTL has not elapsed")
	}
	if in.Backup.After(in.Observed) || in.Restore.After(in.Observed) {
		reasons = append(reasons, "backup or restore drill verification is future evidence")
	}
	if len(ids) != in.Count {
		reasons = append(reasons, "persisted Workspace count does not match the cleanup cohort")
	}
	if !slices.Equal(ids, in.Cohort) {
		reasons = append(reasons, "persisted Workspace cohort does not exactly match the cleanup inventory")
	}
	if digest, err := EvidenceDigest(ids); err != nil || digest != in.CohortDigest {
		reasons = append(reasons, "persisted Workspace cohort digest changed")
	}
	return reasons
}
