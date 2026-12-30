package config

import "testing"

func TestGuestCleanup(t *testing.T) {
	t.Setenv("ENABLE_GUEST_CONNECTION_CLEANUP_TASK", "")
	fields := map[string]string{"GUEST_CONNECTION_INACTIVITY_DAYS": "36500", "GUEST_CONNECTION_CLEANUP_INTERVAL_MINUTES": "1440", "GUEST_CONNECTION_CLEANUP_BATCH_SIZE": "1000"}
	for name := range fields {
		t.Setenv(name, "")
	}
	if c := LoadFromEnv().GuestCleanup; c.Enabled || c.Days != 30 || c.Minutes != 60 || c.Batch != 100 || c.Validate() != nil {
		t.Fatal(c)
	}
	t.Setenv("ENABLE_GUEST_CONNECTION_CLEANUP_TASK", "true")
	for name, max := range fields {
		for _, bad := range []string{"0", "-1", "nan", max + "0"} {
			t.Setenv(name, bad)
			if c := LoadFromEnv().GuestCleanup; !c.Enabled || c.Validate() == nil {
				t.Fatal(name, bad, c)
			}
		}
		t.Setenv(name, max)
	}
	if c := LoadFromEnv().GuestCleanup; !c.Enabled || c.Validate() != nil {
		t.Fatal(c)
	}
}
