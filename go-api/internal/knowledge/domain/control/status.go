package control

import (
	"strings"
	"time"
)

type Record = map[string]any
type Status map[string]any

func cleanRecord(r Record, ledger bool) error {
	delete(r, "id")
	delete(r, "created_at")
	delete(r, "updated_at")
	if !ledger {
		delete(r, "ledger_id")
		delete(r, "tenant_id")
	}
	// The release stores naive UTC timestamps. Match its offset and fixed
	// microsecond precision without interpreting nested JSON evidence.
	for k, v := range r {
		text, ok := v.(string)
		if !ok || !strings.HasSuffix(k, "_at") {
			continue
		}
		t, err := time.Parse("2006-01-02T15:04:05", text)
		if err != nil {
			return err
		}
		r[k] = isoTimestamp(t)
	}
	return nil
}

func BuildStatus(ledger Record, issues, quarantine, diffs, observations []Record) (Status, error) {
	if err := cleanRecord(ledger, true); err != nil {
		return nil, err
	}
	features := Record{}
	for _, k := range []string{"product_routes_enabled", "capability_v2_enabled", "integrated_mode_enabled", "legacy_acl_read_only"} {
		features[k] = ledger[k]
		delete(ledger, k)
	}
	ledger["feature_state"] = features
	ledger["quarantine_count"] = len(quarantine)
	unresolved := 0
	for _, r := range quarantine {
		switch r["source_kind"] {
		case "control_space", "task", "legacy_api_key", "orphan_resource":
			if r["disposition"] != "resolved" {
				unresolved++
			}
		}
	}
	ledger["unresolved_cutover_quarantine"] = unresolved
	for k, list := range map[string][]Record{"issues": issues, "quarantine": quarantine, "shadow_diffs": diffs, "shadow_observations": observations} {
		open := 0
		for _, r := range list {
			if err := cleanRecord(r, false); err != nil {
				return nil, err
			}
			if r["status"] == "open" {
				open++
			}
		}
		if k == "issues" || k == "shadow_diffs" {
			ledger["open_"+k] = open
		}
		ledger[k] = list
	}
	return ledger, nil
}

func (s Status) LegacyReady() bool {
	return s["legacy_dependency_ready"] == true && s["open_issues"] == 0 && s["unresolved_cutover_quarantine"] == 0
}

func isoTimestamp(t time.Time) string {
	t = t.Truncate(time.Microsecond)
	layout := "2006-01-02T15:04:05"
	if t.Nanosecond() != 0 {
		layout += ".000000"
	}
	return t.Format(layout + "-07:00")
}
