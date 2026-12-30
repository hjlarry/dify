package domain

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
)

func TestWorkflowAgentPortableBindings(t *testing.T) {
	const raw = `{"nodes":[{"id":"z","data":{"type":"agent","version":"2","agent_node_kind":"dify_agent","agent_binding":{"agent_id":"old","current_snapshot_id":"old"}}},{"id":"m","data":{"type":"agent"}},{"id":"a","data":{"type":"agent-v2","version":"2","agent_node_kind":"dify_agent"}}],"edges":[]}`
	var w WorkflowDocument
	if err := json.Unmarshal([]byte(raw), &w.Graph); err != nil {
		t.Fatal(err)
	}
	nodes := w.AgentNodes()
	if len(nodes) != 2 || nodes[0].ID != "z" || nodes[1].ID != "a" {
		t.Fatal(nodes)
	}
	p := map[string]AgentPackage{"agent_1": {Schema: 1}}
	generation := uuid.NewString()
	seen := map[string]bool{generation: true}
	g, err := InspectGraph([]byte(raw), true)
	if err != nil {
		t.Fatal(err)
	}
	for i, n := range nodes {
		kind := []string{"inline_agent", "roster_agent"}[i]
		if err = n.ExportBinding(kind, "agent_1", `{"workflow_prompt":"Prompt","session_generation":"`+generation+`","continue_agent_session":false}`); err != nil {
			t.Fatal(err)
		}
		if b := obj(n.Data["agent_binding"]); len(b) != 2 || b["binding_type"] != kind || b["package_ref"] != "agent_1" || n.Data["agent_session_generation"] != generation || n.Data["continue_agent_session"] != false {
			t.Fatal(n.Data)
		}
		node, err := n.ImportBinding(p)
		if err != nil {
			t.Fatal(err)
		}
		gen := text(node.Job["session_generation"])
		if seen[gen] || uuid.Validate(gen) != nil || node.Job["workflow_prompt"] != "Prompt" || node.Job["continue_agent_session"] != false {
			t.Fatal(node)
		}
		seen[gen] = true
		ref := AgentReference{Kind: "inline_agent", Agent: uuid.NewString(), Snapshot: uuid.NewString()}
		if _, err = g.InstallBinding(n.ID, ref, node.Job); err != nil {
			t.Fatal(err)
		}
		if data := g.nodes[n.ID]; data["agent_job"] != nil || data["agent_session_generation"] != gen || obj(data["agent_binding"])["agent_id"] != ref.Agent || obj(data["agent_binding"])["current_snapshot_id"] != ref.Snapshot {
			t.Fatal(data)
		}
	}
}

func TestWorkflowAgentPackageJob(t *testing.T) {
	for _, raw := range []string{`{"mode":"bad"}`, `{"continue_agent_session":"true"}`, `{"session_generation":"foreign"}`, `{"output_routes":{"enabled":true}}`, `{"declared_outputs":[{"name":"text","type":"string"}]}`, `{"unknown":1}`} {
		if _, err := storedWorkflowJob(raw); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
	j, err := workflowJob(nil)
	if err != nil || j["mode"] != "tell_agent_what_to_do" || j["continue_agent_session"] != true || j["declared_outputs"] == nil || obj(j["output_routes"])["enabled"] != false {
		t.Fatal(j, err)
	}
}
