package backend

import (
	"testing"
	"time"
)

func TestAgentCallSettings(t *testing.T) {
	t.Setenv("AGENT_CALL_CONCURRENT_LIMIT", "6")
	t.Setenv("AGENT_CALL_SAAS_CONCURRENT_LIMITS", `{"team":11}`)
	t.Setenv("AGENT_CALL_EXECUTION_TIMEOUT_SECONDS", "43")
	t.Setenv("AGENT_CALL_DISPATCH_LEASE_SECONDS", "21")
	t.Setenv("AGENT_CALL_RECOVERY_INTERVAL_SECONDS", "7")
	l, err := agentCallLimits()
	if err != nil || l.Primary != 6 || len(l.Plans) != 1 || l.Plans["team"] != 11 || l.Timeout != 43*time.Second || l.Lease != 21*time.Second || l.Retry != 7*time.Second {
		t.Fatal(l, err)
	}
	for _, raw := range []string{"bad", "null", `{"sandbox":0}`, `{"team":-1}`} {
		t.Setenv("AGENT_CALL_SAAS_CONCURRENT_LIMITS", raw)
		if _, err = agentCallLimits(); err == nil {
			t.Fatal(raw)
		}
	}
}
