package config

import (
	"os"
	"strings"
	"time"
)

// Community installation events are independent of OpenTelemetry traces.
// Empty endpoints are explicit opt-outs, including for the fallback.
type CommunityTelemetry struct {
	Endpoint, Fallback string
	Interval, Timeout  time.Duration
}

func communityTelemetry(edition string) CommunityTelemetry {
	var c CommunityTelemetry
	if edition != "COMMUNITY" {
		return c
	}
	for _, key := range []string{"DISABLE_TELEMETRY", "DO_NOT_TRACK", "CI"} {
		if disabled, err := maintenanceEnabled(key, false); err != nil || disabled {
			return c
		}
	}
	endpoint := func(key, defaultURL string) string {
		if v, set := os.LookupEnv(key); set {
			return strings.TrimSpace(v)
		}
		return defaultURL
	}
	primary := endpoint("TELEMETRY_ENDPOINT", "https://otel.dify.ai/v1/events")
	timeout := maintenanceNumber("TELEMETRY_TIMEOUT_SECONDS", "3")
	interval := maintenanceNumber("TELEMETRY_HEARTBEAT_INTERVAL_MINUTES", "30")
	if primary == "" || timeout < 1 || interval < 1 || interval > int((1<<63-1)/int64(2*time.Minute)) {
		return c
	}
	return CommunityTelemetry{Endpoint: primary, Fallback: endpoint("TELEMETRY_FALLBACK_ENDPOINT", "https://otel.dify.cn/v1/events"), Timeout: time.Duration(timeout) * time.Second, Interval: time.Duration(interval) * time.Minute}
}
