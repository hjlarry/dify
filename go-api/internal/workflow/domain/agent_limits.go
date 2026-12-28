package domain

import (
	"encoding/json"
	"maps"
	"strings"
)

type AgentToolLimits map[string]ToolReservations

type ToolReservations struct {
	Identity string         `json:"tool_identity"`
	Limit    int            `json:"limit"`
	Used     int            `json:"used"`
	Calls    map[string]int `json:"call_ids"`
}

// A terminal reservation snapshot is cumulative over retries of a single
// execution. Reject a reset, identity switch or a reassigned ordinal.
func (prior AgentToolLimits) Merge(next AgentToolLimits) (AgentToolLimits, error) {
	if len(next) == 0 {
		return prior, nil
	}
	merged := make(AgentToolLimits, len(prior)+len(next))
	maps.Copy(merged, prior)
	for id, v := range next {
		if strings.TrimSpace(v.Identity) == "" || sessionDigest(v.Identity) != id || v.Limit < 1 || v.Used > v.Limit || v.Calls == nil || len(v.Calls) != v.Used {
			return nil, ErrAgentStream
		}
		if old, ok := prior[id]; ok {
			if old.Limit != v.Limit || old.Used > v.Used {
				return nil, ErrAgentStream
			}
			for call, n := range old.Calls {
				if v.Calls[call] != n {
					return nil, ErrAgentStream
				}
			}
		}
		seen := make([]bool, v.Used+1)
		for _, n := range v.Calls {
			if n <= 0 || n > v.Used || seen[n] {
				return nil, ErrAgentStream
			}
			seen[n] = true
		}
		v.Calls = maps.Clone(v.Calls)
		merged[id] = v
	}
	return merged, nil
}

type ToolDisposition struct {
	Identity string `json:"tool_identity"`
	Limit    int    `json:"limit"`
	Used     int    `json:"used"`
	Status   string `json:"execution_status"`
	Reason   string `json:"reason,omitempty"`
}

func ParseToolDisposition(raw any) *ToolDisposition {
	m, ok := raw.(map[string]any)
	if !ok {
		return nil
	}
	for key := range m {
		switch key {
		case "tool_identity", "limit", "used", "execution_status", "reason":
		default:
			return nil
		}
	}
	var v ToolDisposition
	b, err := json.Marshal(m)
	if err != nil || json.Unmarshal(b, &v) != nil || v.Identity == "" || v.Limit <= 0 || v.Used <= 0 || v.Used > v.Limit {
		return nil
	}
	switch v.Status {
	case "not_executed":
		if v.Reason != "duplicate_tool_call" && !(v.Reason == "call_limit_reached" && v.Used == v.Limit) {
			return nil
		}
	case "executed", "unconfirmed":
		if v.Reason != "" {
			return nil
		}
	default:
		return nil
	}
	return &v
}

func (limits AgentToolLimits) Unconfirmed(call string) *ToolDisposition {
	var found *ToolDisposition
	if strings.TrimSpace(call) == "" {
		return nil
	}
	digest := sessionDigest(call)
	for _, s := range limits {
		if n := s.Calls[digest]; n > 0 {
			if found != nil {
				return nil
			}
			found = &ToolDisposition{Identity: s.Identity, Limit: s.Limit, Used: n, Status: "unconfirmed"}
		}
	}
	return found
}
