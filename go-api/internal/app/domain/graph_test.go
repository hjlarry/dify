package domain

import (
	"errors"
	"slices"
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

func TestToolSources(t *testing.T) {
	g, err := InspectGraph([]byte(`{"nodes":[
 {"id":"root","data":{"type":"tool","provider_type":"builtin","provider_id":"weather","tool_name":"lookup","credential_source":"end_user","end_user_auth":{"purpose":"Weather","allowed_credential_types":["api-key"]},"test_credential_id":"chosen"}},
 {"id":"z","data":{"type":"tool","provider_type":"builtin","provider_id":"weather","tool_name":"detail","credential_source":"reuse_node","reuse_node_id":"root","loop_id":"inner"}},
 {"id":"a","parentId":"outer","data":{"type":"tool","provider_type":"builtin","provider_id":"weather","tool_name":"get","credential_source":"reuse_node","reuse_node_id":"root","iteration_id":"outer"}},
 {"id":"outer","data":{"type":"iteration"}},
 {"id":"inner","data":{"type":"loop","iteration_id":"outer"}},
 {"id":"copy","data":{"type":"tool","provider_type":"builtin","provider_id":"weather","tool_name":"get","credential_source":"reuse_node","reuse_node_id":"base"}},
 {"id":"base","data":{"type":"tool","provider_type":"builtin","provider_id":"weather","tool_name":"lookup","credential_id":"shared"}},
 {"id":"note","type":"custom-note","data":{"type":"tool","credential_source":"end_user"}}
 ]}`), true)
	if err != nil {
		t.Fatal(err)
	}
	all, err := g.ToolSources("")
	if err != nil || len(all) != 2 || all[0].Node != "base" || all[0].EndUser || all[0].Credential != "shared" || !slices.Equal(all[0].Nodes, []string{"copy"}) || !slices.Equal(all[1].Nodes, []string{"a", "root", "z"}) {
		t.Fatal(all, err)
	}
	for node, want := range map[string][]string{"a": {"a"}, "outer": {"a", "z"}, "inner": {"z"}, "root": {"root"}} {
		got, err := g.ToolSources(node)
		if err != nil || len(got) != 1 || !got[0].EndUser || got[0].TestCredential != "chosen" || got[0].Tool != "lookup" || !slices.Equal(got[0].Allowed, []string{"api-key"}) || !slices.Equal(got[0].Nodes, want) {
			t.Fatal(node, got, err)
		}
	}
	for _, ref := range []string{"a", "absent", "outer", "z"} {
		g.nodes["a"]["reuse_node_id"] = ref
		if _, err := g.ToolSources("outer"); err == nil {
			t.Fatal("bad reuse reference", ref)
		}
	}
	g.nodes["a"]["reuse_node_id"] = "root"
	g.nodes["a"]["provider_id"] = "somewhere"
	if _, err := g.ToolSources(""); err == nil {
		t.Fatal("mixed providers")
	}
	if _, err := g.ToolSources("inner"); err != nil {
		t.Fatal("unrelated invalid node", err)
	}
	delete(g.nodes["root"], "end_user_auth")
	if _, err := g.ToolSources("inner"); err == nil {
		t.Fatal("invalid root")
	}
	if _, err := g.ToolSources("note"); err == nil {
		t.Fatal("selected a note")
	}
}

func TestToolReuseAliases(t *testing.T) {
	graph, err := InspectGraph([]byte(`{"nodes":[
 {"id":"root","data":{"type":"tool","provider_type":"plugin","provider_id":"jina","tool_name":"search"}},
 {"id":"reuse","data":{"type":"tool","provider_type":"plugin","provider_id":"langgenius/jina_tool/jina","tool_name":"read","credential_source":"reuse_node","reuse_node_id":"root"}}
 ]}`), false)
	if err != nil {
		t.Fatal(err)
	}
	sources, err := graph.ToolSources("")
	if err != nil || len(sources) != 1 || sources[0].Node != "root" || sources[0].Provider != "jina" {
		t.Fatal(sources, err)
	}
	root, reuse := graph.nodes["root"], graph.nodes["reuse"]
	for _, tc := range []struct {
		kind, left, right string
		ok                bool
	}{
		{"plugin", "weather", "langgenius/weather/weather", true},
		{"plugin", "weather", "other/weather/weather", false},
		{"plugin", "weather", "langgenius/another/weather", false},
		{"builtin", "time", "langgenius/time/time", false},
		{"builtin", "time", "time", true},
		{"plugin", "time", "langgenius/time/time", true},
		{"plugin", "bad/id", "also/bad", false},
	} {
		root["provider_type"], reuse["provider_type"] = tc.kind, tc.kind
		root["provider_id"], reuse["provider_id"] = tc.left, tc.right
		if err := graph.ValidatePublish(PublishPolicy{}, nil, false); (err == nil) != tc.ok {
			t.Fatal(tc, err)
		}
	}
	root["provider_type"], reuse["provider_type"] = "builtin", "plugin"
	root["provider_id"], reuse["provider_id"] = "jina", "jina"
	if err := graph.ValidatePublish(PublishPolicy{}, nil, false); err == nil {
		t.Fatal("cross-kind reuse")
	}
}
