package domain

import (
	"testing"
)

func TestToolReservationCarryOver(t *testing.T) {
	id, call1, call2 := sessionDigest("tool"), sessionDigest("first"), sessionDigest("second")
	snapshot := AgentToolLimits{id: {Identity: "tool", Limit: 2, Used: 1, Calls: map[string]int{call1: 1}}}
	prior, err := AgentToolLimits(nil).Merge(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	snapshot[id].Calls[call1] = 2
	if got := prior.Unconfirmed("first"); got == nil || got.Status != "unconfirmed" || got.Used != 1 {
		t.Fatal(got)
	}
	for _, next := range []ToolReservations{
		{Identity: "tool", Limit: 2, Used: 0, Calls: map[string]int{}},
		{Identity: "tool", Limit: 1, Used: 1, Calls: map[string]int{call1: 1}},
		{Identity: "wrong", Limit: 2, Used: 1, Calls: map[string]int{call1: 1}},
		{Identity: "tool", Limit: 2, Used: 2, Calls: map[string]int{call1: 1, call2: 1}},
		{Identity: "tool", Limit: 2, Used: 2, Calls: map[string]int{call1: 2, call2: 1}},
	} {
		if _, err := prior.Merge(AgentToolLimits{id: next}); err == nil {
			t.Error(next)
		}
	}
	current, err := prior.Merge(AgentToolLimits{id: {Identity: "tool", Limit: 2, Used: 2, Calls: map[string]int{call1: 1, call2: 2}}})
	if err != nil || current.Unconfirmed("second").Used != 2 || prior.Unconfirmed("second") != nil {
		t.Fatal(current, prior, err)
	}
	raw := map[string]any{"tool_identity": "tool", "limit": 2, "used": 2, "execution_status": "not_executed", "reason": "call_limit_reached"}
	if d := ParseToolDisposition(raw); d == nil || d.Reason != "call_limit_reached" {
		t.Fatal(d)
	}
	raw["used"] = 1
	if ParseToolDisposition(raw) != nil {
		t.Fatal("invalid decline")
	}
}
