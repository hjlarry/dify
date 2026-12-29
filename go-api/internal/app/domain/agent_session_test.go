package domain

import (
	"testing"

	"github.com/google/uuid"
)

func TestComposerSessionGeneration(t *testing.T) {
	g, err := InspectGraph([]byte(`{"nodes":[{"id":"n","data":{"type":"agent","version":"2","agent_node_kind":"dify_agent","agent_binding":{"binding_type":"inline_agent"}}}]}`), true)
	if err != nil {
		t.Fatal(err)
	}
	ref := AgentReference{Kind: "inline_agent", Agent: uuid.NewString(), Snapshot: uuid.NewString()}
	apply := func(previous string, job map[string]any, want bool) (string, string) {
		t.Helper()
		c, err := ParseAgentComposer(map[string]any{"variant": "workflow", "save_strategy": "node_job_only", "node_job": job}, true)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := g.ApplyNodeJob("n", previous, c, ref)
		if err != nil {
			t.Fatal(err)
		}
		stored, err := StoredNodeJob(raw)
		if err != nil {
			t.Fatal(err)
		}
		generation := text(stored["session_generation"])
		data := g.nodes["n"]
		if uuid.Validate(generation) != nil || stored["continue_agent_session"] != want || data["continue_agent_session"] != want || data["agent_session_generation"] != generation || obj(data["agent_binding"])["current_snapshot_id"] != ref.Snapshot {
			t.Fatal(data, stored)
		}
		return raw, generation
	}
	first, id := apply("", map[string]any{"continue_agent_session": false}, false)
	next, same := apply(first, map[string]any{"session_generation": uuid.NewString(), "workflow_prompt": "updated"}, false)
	if same != id {
		t.Fatal("omitted mode reset the session")
	}
	again, unchanged := apply(next, map[string]any{"continue_agent_session": false}, false)
	if unchanged != id {
		t.Fatal("same mode reset the session")
	}
	_, fresh := apply(again, map[string]any{"continue_agent_session": true, "session_generation": id}, true)
	if fresh == id {
		t.Fatal("reused a prior generation")
	}
}
