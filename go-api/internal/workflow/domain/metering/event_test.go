package metering

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func eventFixture(t *testing.T) Event {
	t.Helper()
	d := json.NewDecoder(strings.NewReader(`{"id":"evt-1","type":"sandbox.lifecycle.paused","version":"v2","sandboxTeamId":"proj","sandboxId":"box","sandboxExecutionId":"exe","timestamp":"2026-06-02T02:00:05.123+02:00","sandboxTemplateId":"tpl","eventData":{"execution":{"startedAt":"2026-06-02T00:00:00Z","executionTime":0,"vcpuCount":2,"memoryMb":512},"sandboxMetadata":{"测试":"一😀"}}}`))
	d.UseNumber()
	e := Event{ID: "evt-1", Type: "sandbox.lifecycle.paused", Source: "provider"}
	if err := d.Decode(&e.Payload); err != nil {
		t.Fatal(err)
	}
	return e
}

func TestProviderEvent(t *testing.T) {
	start := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	now := start.Add(48 * time.Hour)
	e := eventFixture(t)
	got, err := e.Normalize("proj", start, now)
	// Generated with 1.21.1 _provider_values and _canonical_hash.
	const digest = "110db1a12c3baa4dd4105f8cb06ec8610de58a00fc11a548b213db2eac56eb1d"
	if err != nil || got.Hash != digest || got.Canonical["timestamp"] != "2026-06-02T00:00:05.123000Z" {
		t.Fatal(got, err)
	}
	delete(e.Payload, "eventData")
	e.Payload["data"] = map[string]any{"execution": map[string]any{"started_at": "2026-06-02T08:00:00+08:00", "execution_time": 0, "vcpu_count": 2, "memory_mb": 512}, "sandbox_metadata": map[string]any{"测试": "一😀"}}
	if next, err := e.Normalize("proj", start, now); err != nil || next.Hash != digest {
		t.Fatal(next, err)
	}
	if _, err = e.Normalize("other", start, now); err != Failure("provider_project_mismatch") {
		t.Fatal(err)
	}
	for _, v := range []any{true, -1, "10", json.Number("1.0"), json.Number("9223372036854775808")} {
		e.Payload["data"].(map[string]any)["execution"].(map[string]any)["execution_time"] = v
		if _, err = e.Normalize("proj", start, now); err != Failure("invalid_provider_quantity") {
			t.Fatal(v, err)
		}
	}
	other := "other"
	e.Execution = &other
	if _, err = e.Normalize("proj", start, now); err != Failure("provider_envelope_mismatch") {
		t.Fatal(err)
	}
	e.Payload["sandboxExecutionId"] = []any{}
	e.Execution = nil
	if _, err = e.Normalize("proj", start, now); err != Failure("invalid_provider_identifier") {
		t.Fatal(err)
	}
}

func TestMeteringScope(t *testing.T) {
	s := Scope{Project: " proj ", Start: "2026-06-02T00:00:00Z"}
	if _, err := s.Activation("proj"); err != Failure("sandbox_metering_disabled") {
		t.Fatal(err)
	}
	s.Enabled = true
	if _, err := s.Activation("wrong"); err != Failure("sandbox_metering_project_not_allowed") {
		t.Fatal(err)
	}
	if at, err := s.Activation("proj"); err != nil || ISO(at) != s.Start {
		t.Fatal(at, err)
	}
	for _, test := range []struct {
		value string
		want  Failure
	}{
		{"2026-06-02T00:00:00", "sandbox_metering_start_not_configured"},
		{"invalid", "sandbox_metering_start_not_configured"},
		{"2026-06-02T00:00:00.1Z", "sandbox_metering_start_requires_whole_second"},
	} {
		s.Start = test.value
		if _, err := s.Activation("proj"); err != test.want {
			t.Fatal(err)
		}
	}
}

func TestCollectorCheckpoint(t *testing.T) {
	start, _ := Timestamp("2026-06-01T00:00:00Z")
	now, _ := Timestamp("2026-06-02T00:00:00Z")
	mark := "2026-06-01T01:00:00Z"
	e := Event{ID: "cp", Source: "application", Type: "collector_checkpoint", Payload: map[string]any{
		"completed": true, "mode": "full", "window_start": ISO(start), "window_end": mark, "scan_started_at": ISO(now), "pages": 1, "events": 0}}
	if d, err := e.Normalize("proj", start, now); err != nil || ISO(d.Occurred) != mark || d.Hash == "" {
		t.Fatal(d, err)
	}
	for key, v := range map[string]any{"pages": 0, "completed": 1, "events": false, "mode": "bad", "window_end": "2026-05-31T11:00:00Z", "scan_started_at": "2026-06-02T00:00:01Z"} {
		old := e.Payload[key]
		e.Payload[key] = v
		if _, err := e.Normalize("proj", start, now); err != Failure("invalid_collector_checkpoint") {
			t.Fatal(key, err)
		}
		e.Payload[key] = old
	}
	e.Type = "collector_retention_gap"
	e.Payload = map[string]any{"uncovered_start": ISO(start), "uncovered_end": mark, "assumed_retention_seconds": 1}
	if _, err := e.Normalize("proj", start, now); err != Failure("invalid_collector_retention_gap") {
		t.Fatal(err)
	}
	e.Timestamp = &mark
	if _, err := e.Normalize("proj", start, now); err != nil {
		t.Fatal(err)
	}
	mark = "2026-05-31T00:00:00Z"
	if d, err := e.Normalize("proj", start, now); err != nil || d.Canonical != nil {
		t.Fatal(d, err)
	}
}
