package nodes_test

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

func TestRetainedNodeRegistry(t *testing.T) {
	raw, err := os.ReadFile("../parity/testdata/graphon/manifest.json")
	var reference struct{ Registry map[string][]string }
	if err != nil || json.Unmarshal(raw, &reference) != nil || len(reference.Registry) == 0 {
		t.Fatal("missing Graphon registry", err)
	}
	rt := nodes.Runtime{Owner: agentOwner()}
	registry := rt.Registry()
	expected := 0
	for name, versions := range reference.Registry {
		for _, version := range versions {
			expected++
			key := engine.Key{Type: name, Version: version}
			config := engine.Fields{"type": name, "version": version}
			if name == "agent" && version == "2" {
				config["agent_node_kind"] = "dify_agent"
			}
			def, err := workflow.ResolveNode(config)
			if err != nil || def.Type != name || def.Version != version || registry[key] == nil {
				t.Errorf("%v -> %v: %v", key, def, err)
			}
		}
	}
	if len(registry) != expected {
		t.Fatal("unexpected executors", len(registry), expected)
	}
	for _, c := range []struct{ typ, version, kind, want, rev string }{
		{"variable-assigner", "1", "", "variable-aggregator", "1"},
		{"agent", "2", "", "agent", "1"},
		{"agent-v2", "2", "dify_agent", "agent", "2"},
	} {
		config := engine.Fields{"type": c.typ, "version": c.version}
		if c.kind != "" {
			config["agent_node_kind"] = c.kind
		}
		def, err := workflow.ResolveNode(config)
		if err != nil || def.Type != c.want || def.Version != c.rev || registry[engine.Key{Type: def.Type, Version: def.Version}] == nil {
			t.Fatal(def, err)
		}
	}
	delete(registry, engine.Key{Type: "start", Version: "1"})
	var session string
	rt.Forms = func(_ context.Context, in engine.Invocation) (nodes.Form, error) {
		if session == "" {
			session = in.ID
			return nodes.Form{ID: session, NodeID: "form", Status: "waiting"}, nil
		}
		if session != in.ID || session != in.SessionID {
			t.Error("recreated the paused form")
		}
		return nodes.Form{ID: session, NodeID: "form", Status: "submitted", Action: "yes", Data: engine.Fields{"detail": "approved"}}, nil
	}
	p, err := workflow.Compiler().Compile([]byte(`{"nodes":[
 {"id":"start","data":{"type":"start"}},
 {"id":"form","data":{"type":"human-input","inputs":[{"type":"paragraph","output_variable_name":"detail"}],"user_actions":[{"id":"yes","title":"Approve"}]}},
 {"id":"select","data":{"type":"variable-assigner","variables":[["form","detail"],["start","fallback"]]}},
 {"id":"end","data":{"type":"end","outputs":[{"variable":"result","value_selector":["select","output"]}]}}
 ],"edges":[{"source":"start","target":"form"},{"source":"form","sourceHandle":"yes","target":"select"},{"source":"select","target":"end"}]}`), "")
	if err != nil {
		t.Fatal(err)
	}
	e := rt.Engine()
	if e.MaxSteps != 500 || e.MaxTime != time.Hour || e.ResumeLoop == nil || e.ResumeWorkflow == nil {
		t.Fatal("missing engine limits or resume hooks")
	}
	out, err := e.Run(t.Context(), p, nil, nil)
	if err != nil || out.Status != engine.Paused || out.RunID != "run" || len(out.Checkpoint) == 0 {
		t.Fatal(out.Status, err)
	}
	out, err = rt.Engine().Resume(t.Context(), p, out.Checkpoint, nil)
	if err != nil || out.Status != engine.Succeeded || out.Outputs["result"] != "approved" {
		t.Fatal(out, err)
	}
}
