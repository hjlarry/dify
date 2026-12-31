package control

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCutoverInputAndPersistedWatermarks(t *testing.T) {
	const mark = `{"membership_epoch":"3","space_acl_epoch":true,"external_access_epoch":false,"content_policy_revision":4.0}`
	const raw = `{"tenant_id":"ABC12345-ABCD-1234-5678-90ABCDEFABCE","expected_cas_version":"0","final_task_watermark":2e1,"applied_task_watermark":0,"final_revision_watermark":` + mark + `,"applied_revision_watermark":` + mark + `}`
	delta, err := ParseInput[FinalDeltaInput]([]byte(raw))
	if err != nil || delta.FinalTasks != 20 || delta.Tenant != "abc12345-abcd-1234-5678-90abcdefabce" || delta.Final != delta.Applied || delta.Final != (Watermark{Membership: 3, SpaceACL: 1, Policy: 4}) {
		t.Fatal(delta, err)
	}
	for _, invalid := range []string{"null", "[]", "", strings.Replace(raw, "2e1", "2.1", 1), strings.Replace(raw, "2e1", "9223372036854775808", 1), strings.Replace(raw, "2e1", `"twenty"`, 1)} {
		if _, err := ParseInput[FinalDeltaInput]([]byte(invalid)); err == nil {
			t.Fatal(invalid)
		}
	}
	// Persisted authorization epochs are integers. Only operator input may be coerced.
	const valid = `{"membership_epoch":3,"space_acl_epoch":1,"external_access_epoch":0,"content_policy_revision":4}`
	for _, invalid := range []string{mark, "{}", strings.Replace(valid, `"space_acl_epoch"`, `"other"`, 1), strings.Replace(valid, ":0", ":-1", 1), strings.Replace(valid, ":0", ":null", 1)} {
		var w Watermark
		if err := json.Unmarshal([]byte(invalid), &w); err == nil {
			t.Fatal(invalid)
		}
	}
}

func TestLegacyTaskExpiry(t *testing.T) {
	for raw, want := range map[string]LegacyExpiry{
		`"2025-01-02T03:04:05"`:                 "2025-01-02T03:04:05",
		`"2025-01-02T03:04:05.123456789+08:00"`: "2025-01-02T03:04:05.123456+08:00",
		`"2025-01-02T03:04:05Z"`:                "2025-01-02T03:04:05+00:00",
		`"2025-02-29T03:04:05"`:                 "", `123`: "",
	} {
		var expiry LegacyExpiry
		if err := json.Unmarshal([]byte(raw), &expiry); (err == nil) != (want != "") || expiry != want {
			t.Fatal(raw, expiry, err)
		}
	}
}

func TestCleanupEvidenceCohort(t *testing.T) {
	ids := []string{"00000000-0000-0000-0000-000000000001", "00000000-0000-0000-0000-000000000002"}
	digest, err := EvidenceDigest(ids)
	if err != nil {
		t.Fatal(err)
	}
	in := CleanupReadinessEvidenceInput{
		CleanupPlan: CleanupPlan{Tenant: ids[0]}, Count: 2, Cohort: ids, CohortDigest: digest,
		Targets: []string{"legacy_snapshot_foreign_keys", "legacy_acl_routes", "legacy_acl_schema", "legacy_api_key_schema", "legacy_v1_auth", "raw_list_create_proxy"},
	}
	if err := in.validate(); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*CleanupReadinessEvidenceInput){
		func(v *CleanupReadinessEvidenceInput) { v.Targets = append([]string{v.Targets[1]}, v.Targets[1:]...) },
		func(v *CleanupReadinessEvidenceInput) { v.Count = 3 },
		func(v *CleanupReadinessEvidenceInput) { v.Tenant = "missing" },
		func(v *CleanupReadinessEvidenceInput) { v.Cohort = []string{ids[0], ids[0]} },
		func(v *CleanupReadinessEvidenceInput) { v.Cohort = []string{ids[1], ids[0]} },
		func(v *CleanupReadinessEvidenceInput) { v.CohortDigest = "old" },
		func(v *CleanupReadinessEvidenceInput) { v.Calls = 1; v.Access = 1; v.Member = 1 },
		func(v *CleanupReadinessEvidenceInput) { v.Key = 1 },
	} {
		invalid := in
		mutate(&invalid)
		if err := invalid.validate(); err == nil {
			t.Fatal(invalid)
		}
	}
}
