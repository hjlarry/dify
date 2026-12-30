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

func TestSpaceLifecycleReadiness(t *testing.T) {
	flags := []string{"KNOWLEDGE_FS_LIFECYCLE_WORKER_ENABLED", "KNOWLEDGE_FS_INTEGRATED_PROVISION_READY", "KNOWLEDGE_FS_LEGACY_ACL_FREEZE_READY", "KNOWLEDGE_FS_CAPABILITY_V2_ENABLED"}
	for _, name := range []string{"POLL_INTERVAL_SECONDS", "LEASE_SECONDS", "BATCH_SIZE"} {
		t.Setenv("KNOWLEDGE_FS_LIFECYCLE_"+name, "")
	}
	for mask := 0; mask < 16; mask++ {
		for i, key := range flags {
			t.Setenv(key, []string{"false", "true"}[(mask>>i)&1])
		}
		c := LoadFromEnv()
		v := c.SpaceLifecycle
		if v.Ready(c.SpaceCapabilities) != (mask == 15) || v.Interval != 15*time.Second || v.Batch != 25 || v.LeaseSeconds != 60 || v.Validate() != nil {
			t.Fatal(mask, v)
		}
	}
	for name, val := range map[string]string{"POLL_INTERVAL_SECONDS": "301", "LEASE_SECONDS": "601", "BATCH_SIZE": "1001"} {
		key := "KNOWLEDGE_FS_LIFECYCLE_" + name
		for _, bad := range []string{"0", val, "none"} {
			t.Setenv(key, bad)
			if LoadFromEnv().SpaceLifecycle.Validate() == nil {
				t.Error(key, bad)
			}
		}
		t.Setenv(key, "")
	}
}
