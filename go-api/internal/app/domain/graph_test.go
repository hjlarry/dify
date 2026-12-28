package domain

import (
	"errors"
	"testing"
)

func TestLifecycleChecks(t *testing.T) {
	g, err := InspectGraph([]byte(`{"nodes":[{"id":"s","data":{"type":"start"}},{"id":"n","data":{"type":"unknown"}},{"id":"x","data":{"type":"code"}}],"edges":[{"source":"s","target":"n"},{"source":"x","target":"x"}]}`), false)
	if err != nil {
		t.Fatal(err)
	}
	if err := g.ValidatePublish(PublishPolicy{MaxDepth: 2}, nil, false); err != nil {
		t.Fatal(err)
	}
	if err := g.ValidatePublish(PublishPolicy{MaxDepth: 1}, nil, false); err == nil {
		t.Fatal("ignored branch depth")
	}
	g.edges = append(g.edges, map[string]any{"source": "n", "target": "s"})
	if err := g.ValidatePublish(PublishPolicy{MaxDepth: 5}, nil, false); err == nil || err.Error() != "Workflow branches cannot contain cycles" {
		t.Error(err)
	}
	if err := g.ValidatePublish(PublishPolicy{}, nil, false); err != nil {
		t.Fatal("compiled too early", err)
	}
	g, err = InspectGraph([]byte(`{"nodes":[{"id":"a","data":{"type":"trigger-plugin"}},{"id":"b","data":{"type":"trigger-schedule"}},{"id":"c","data":{"type":"trigger-webhook"}}]}`), false)
	if err != nil {
		t.Fatal(err)
	}
	var limit *TriggerLimit
	if err := g.ValidatePublish(PublishPolicy{Sandbox: true}, nil, false); !errors.As(err, &limit) || limit.Count != 3 {
		t.Fatal(err)
	}
	g, err = InspectGraph([]byte(`{"nodes":[{"id":"a","data":{"type":"llm","model_selector":["env","model"]}}]}`), false)
	if err != nil {
		t.Fatal(err)
	}
	if err := g.ValidatePublish(PublishPolicy{}, nil, false); err == nil {
		t.Error("unresolved model accepted")
	}
	if err := g.ValidatePublish(PublishPolicy{}, Variables{{Name: "model", Type: "llm"}}, false); err != nil {
		t.Fatal(err)
	}
	g, err = InspectGraph([]byte(`{"nodes":[{"id":"a","data":{"type":"tool","credential_source":"end_user","provider_type":"plugin","provider_id":"weather","tool_name":"lookup"}},{"id":"b","data":{"type":"tool","credential_source":"reuse_node","reuse_node_id":"a","provider_type":"plugin","provider_id":"weather","tool_name":"get"}}]}`), false)
	if err != nil {
		t.Fatal(err)
	}
	if err := g.ValidatePublish(PublishPolicy{}, nil, false); err == nil {
		t.Fatal("incomplete authorization")
	}
	g.nodes["a"]["end_user_auth"] = map[string]any{"allowed_credential_types": []any{"api-key"}, "purpose": "weather"}
	if err := g.ValidatePublish(PublishPolicy{}, nil, false); err != nil {
		t.Fatal(err)
	}
	if err := g.ValidatePublish(PublishPolicy{}, nil, true); err == nil {
		t.Fatal("workflow tool uses personal authentication")
	}
	g.nodes["b"]["provider_id"] = "mismatched"
	if err := g.ValidatePublish(PublishPolicy{}, nil, false); err == nil {
		t.Fatal("cross-provider auth")
	}
}
