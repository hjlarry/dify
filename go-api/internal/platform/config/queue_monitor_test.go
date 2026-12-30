package config

import (
	"testing"
	"time"
)

func TestQueueMonitorSettings(t *testing.T) {
	t.Setenv("ENABLE_DATASETS_QUEUE_MONITOR", "")
	if c, err := loadQueueMonitor(); err != nil || c.Interval != 0 {
		t.Fatal(c, err)
	}
	t.Setenv("ENABLE_DATASETS_QUEUE_MONITOR", "true")
	t.Setenv("QUEUE_MONITOR_INTERVAL", "0")
	t.Setenv("QUEUE_MONITOR_THRESHOLD", "")
	t.Setenv("QUEUE_MONITOR_ALERT_EMAILS", "ops@example.org")
	if c, err := loadQueueMonitor(); err != nil || c.Interval != 30*time.Minute || c.Threshold != 200 || c.Recipients != "ops@example.org" {
		t.Fatal(c, err)
	}
	t.Setenv("QUEUE_MONITOR_INTERVAL", "0.25")
	t.Setenv("QUEUE_MONITOR_THRESHOLD", "0")
	if c, err := loadQueueMonitor(); err != nil || c.Interval != 15*time.Second || c.Threshold != 0 {
		t.Fatal(c, err)
	}
	for _, bad := range []string{"bad", "NaN", "Inf", "-1", "1e99"} {
		t.Setenv("QUEUE_MONITOR_INTERVAL", bad)
		if _, err := loadQueueMonitor(); err == nil {
			t.Fatal("accepted invalid interval", bad)
		}
		t.Setenv("QUEUE_MONITOR_INTERVAL", "1")
		t.Setenv("QUEUE_MONITOR_THRESHOLD", bad)
		if _, err := loadQueueMonitor(); err == nil {
			t.Fatal("accepted invalid threshold", bad)
		}
		t.Setenv("QUEUE_MONITOR_THRESHOLD", "0")
	}
}
