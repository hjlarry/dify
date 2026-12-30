package config

import (
	"testing"
	"time"
)

func TestCommunityTelemetrySettings(t *testing.T) {
	keys := []string{"CI", "DO_NOT_TRACK", "DISABLE_TELEMETRY"}
	for _, k := range keys {
		t.Setenv(k, "false")
	}
	t.Setenv("TELEMETRY_ENDPOINT", "http://127.0.0.1:1/events")
	t.Setenv("TELEMETRY_FALLBACK_ENDPOINT", "")
	t.Setenv("TELEMETRY_HEARTBEAT_INTERVAL_MINUTES", "")
	t.Setenv("TELEMETRY_TIMEOUT_SECONDS", "")
	c := communityTelemetry("COMMUNITY")
	if c.Endpoint == "" || c.Fallback != "" || c.Interval != 30*time.Minute || c.Timeout != 3*time.Second {
		t.Fatal(c)
	}
	for _, edition := range []string{"CLOUD", "ENTERPRISE", ""} {
		if communityTelemetry(edition).Endpoint != "" {
			t.Fatal(edition)
		}
	}
	for _, k := range keys {
		t.Run(k, func(t *testing.T) {
			for _, v := range []string{"1", "on", "YeS", "invalid"} {
				t.Setenv(k, v)
				if communityTelemetry("COMMUNITY").Endpoint != "" {
					t.Fatal(k, v)
				}
			}
		})
	}
	t.Setenv("TELEMETRY_HEARTBEAT_INTERVAL_MINUTES", "60")
	t.Setenv("TELEMETRY_TIMEOUT_SECONDS", "5")
	if cfg := communityTelemetry("COMMUNITY"); cfg.Interval != time.Hour || cfg.Timeout != 5*time.Second {
		t.Fatal(cfg)
	}
	t.Setenv("TELEMETRY_ENDPOINT", "")
	if communityTelemetry("COMMUNITY").Endpoint != "" {
		t.Fatal("empty endpoint enabled")
	}
}
