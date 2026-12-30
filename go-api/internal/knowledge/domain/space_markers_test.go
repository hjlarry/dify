package domain

import (
	"encoding/json"
	"testing"
)

func TestRecordedPolicy(t *testing.T) {
	for i, raw := range []Object{
		{"mode": "manual", "enabled": false},
		{"mode": "interval", "enabled": true, "custom_interval_seconds": nil},
		{"mode": "custom", "enabled": true, "customIntervalSeconds": json.Number("3600")},
		{"mode": "custom", "enabled": false, "custom_interval_seconds": 2592000},
		{"mode": "manual", "enabled": "false"},
		{"mode": "manual", "enabled": true, "custom_interval_seconds": 3600},
		{"mode": "custom", "enabled": true, "customIntervalSeconds": json.Number("3600.0")},
		{"mode": "custom", "enabled": true, "customIntervalSeconds": true},
		{"mode": "custom", "enabled": true, "customIntervalSeconds": 3599},
		{"mode": "custom", "enabled": true, "customIntervalSeconds": 2592001},
		{"mode": "interval", "enabled": true, "extra": true},
	} {
		m := ImportMarker{Policy: raw}
		if _, err := m.SyncPolicy(); (err == nil) != (i < 4) {
			t.Fatal(raw, err)
		}
	}
	meta := Object{"providerKind": "website", "initialImport": Object{"workflowId": "first"}}
	m := ImportFor(meta, "initialImport", "first")
	if m == nil || m.Kind != "website-crawl-import" || ImportFor(meta, "initialImport", "other") != nil {
		t.Fatal(m)
	}
	if policy, err := m.SyncPolicy(); err != nil || policy["mode"] != "manual" || policy["enabled"] != false {
		t.Fatal(policy, err)
	}
	meta["providerKind"] = "online-drive"
	if ImportFor(meta, "initialImport", "first") != nil {
		t.Fatal("wrong provider")
	}
}
