package config

import (
	"testing"
	"time"
)

func TestSpaceBackground(t *testing.T) {
	t.Setenv("KNOWLEDGE_FS_BACKGROUND_WORKER_ENABLED", "false")
	t.Setenv("KNOWLEDGE_FS_BACKGROUND_TASK_TIMEOUT_SECONDS", "")
	t.Setenv("KNOWLEDGE_FS_BACKGROUND_POLL_INTERVAL_SECONDS", "")
	if c := LoadFromEnv().SpaceBackground; c.Enabled || c.Interval != 5*time.Second || c.Timeout != 2*time.Hour {
		t.Fatal(c)
	}
	t.Setenv("KNOWLEDGE_FS_BACKGROUND_WORKER_ENABLED", "true")
	for _, row := range []struct {
		interval, timeout string
		ok                bool
	}{{"0", "300", false}, {"1", "300", true}, {"60", "14400", true}, {"61", "7200", false}, {"5", "100000", false}, {"5", "abc", false}} {
		t.Setenv("KNOWLEDGE_FS_BACKGROUND_TASK_TIMEOUT_SECONDS", row.timeout)
		t.Setenv("KNOWLEDGE_FS_BACKGROUND_POLL_INTERVAL_SECONDS", row.interval)
		if cfg := LoadFromEnv().SpaceBackground; (cfg.Validate() == nil) != row.ok {
			t.Fatal(row)
		}
	}
}
