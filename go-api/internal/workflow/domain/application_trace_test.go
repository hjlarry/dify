package domain

import "testing"

func TestTraceGraphSelection(t *testing.T) {
	for graph, want := range map[string]bool{
		`{"nodes":[{"data":{"type":"agent","version":"2","agent_node_kind":"dify_agent"}}]}`:  true,
		`{"nodes":[{"data":{"type":"agent-v2","version":2,"agent_node_kind":"dify_agent"}}]}`: true,
		`{"nodes":[{"data":{"type":"agent","version":"1","agent_node_kind":"dify_agent"}}]}`:  false,
		`{"nodes":[{"data":{"type":"agent","version":"2","agent_node_kind":"strategy"}}]}`:    false,
		`{"nodes":[{"data":{"type":"tool","version":"2","agent_node_kind":"dify_agent"}}]}`:   false,
		`{"nodes":[{"data":{"type":"agent","version":2.0,"agent_node_kind":"dify_agent"}}]}`:  false,
		`{`: false,
	} {
		e := Execution{Definition: Version{Graph: graph}}
		if e.HasNativeAgent() != want {
			t.Errorf("native graph %s want %t", graph, want)
		}
	}
}
