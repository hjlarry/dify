package domain

import "testing"

func TestAgentMonitorDecimalContext(t *testing.T) {
	// PostgreSQL fixed-scale numerics after addition to Decimal(0).
	for raw, want := range map[string]string{
		"0": "0", "1.0000000": "1.0000000", "0.0000001": "1E-7",
		"0.000000000001000000000000000000":  "1.000000000000000000E-12",
		"1.234567890123456789012345678955":  "1.234567890123456789012345679",
		"1.234567890123456789012345678500":  "1.234567890123456789012345678",
		"0.999999999999999999999999999999":  "1.000000000000000000000000000",
		"-0.000000009000000000000000000000": "-9.000000000000000000000E-9",
	} {
		if v := agentCost(raw); v != want {
			t.Error(raw, v, want)
		}
	}
}

func TestAgentMonitorSourceSelector(t *testing.T) {
	for input, want := range map[string]string{"WEB": "web-app", " explore_APP ": "explore", "service_api": "service-api", "dev": "debugger", "trigger": "trigger", "openapi": "openapi"} {
		if s, err := ParseLogSource(input); err != nil || s.Kind != "webapp" || s.Invoke != want {
			t.Fatal(input, s, err)
		}
	}
	s, err := ParseLogSource("workflow:app:wf:2026-08-01 01:02:03:node")
	if err != nil || s.App != "app" || s.Workflow != "wf" || s.Version != "2026-08-01 01:02:03" || s.Node != "node" {
		t.Fatal(s, err)
	}
	for _, source := range []string{"webapp:", "webapp:app:node", "direct:", "workflow:app::v:node", "workflow:app:wf::node", "caller", "invalid"} {
		if _, err := ParseLogSource(source); err == nil {
			t.Error(source)
		}
	}
}
