package domain

import (
	"encoding/json"
	"strings"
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

func TestDraftAgentProjection(t *testing.T) {
	const graph = `{"nodes":[{"id":"n","data":{"type":"agent","version":"2","agent_node_kind":"dify_agent","agent_binding":{"binding_type":"inline_agent"},"agent_session_generation":"stale","agent_task":"old"}}],"viewport":{"x":9007199254740993}}`
	if raw, err := ProjectDraftAgents(graph, nil); err != nil || string(raw) != graph {
		t.Fatal(err, string(raw))
	}
	agent, snapshot, session := uuid.NewString(), uuid.NewString(), uuid.NewString()
	job := `{"continue_agent_session":false,"session_generation":"` + session + `","workflow_prompt":"Task from editor","declared_outputs":[{"name":"amount","type":"number"}],"output_routes":{"enabled":true,"routes":[{"id":"left","name":"A"},{"id":"right","name":"B"}]}}`
	for _, kind := range []string{"inline_agent", "roster_agent"} {
		binding := View{"binding_type": kind, "agent_id": agent, "current_snapshot_id": snapshot}
		input, err := json.Marshal(View{"n": View{"binding": binding, "job": job, "unavailable": kind == "roster_agent"}})
		if err != nil {
			t.Fatal(err)
		}
		raw, err := ProjectDraftAgents(graph, input)
		if err != nil || !strings.Contains(string(raw), "9007199254740993") {
			t.Fatal(err, string(raw))
		}
		g, err := InspectGraph(raw, true)
		if err != nil {
			t.Fatal(err)
		}
		data := g.nodes["n"]
		if data["continue_agent_session"] != false || data["agent_session_generation"] != session || data["agent_task"] != "Task from editor" ||
			obj(data["agent_output_routes"])["enabled"] != true || len(entries(data["agent_declared_outputs"])) != 1 {
			t.Error(data)
		}
		b := obj(data["agent_binding"])
		if b["binding_type"] != "inline_agent" || b["is_unavailable"] != nil {
			t.Error("pending inline binding replaced", b)
		}
		if kind == "inline_agent" && (b["agent_id"] != agent || b["current_snapshot_id"] != snapshot) || kind == "roster_agent" && len(b) != 1 {
			t.Error(kind, b)
		}
	}
}
