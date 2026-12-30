package generation

import (
	"encoding/json"
	"strings"
	"testing"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

func TestBuilder(t *testing.T) {
	nodes := []Object{{"id": "s", "node_type": "start", "action": "keep"}, {"id": "m", "node_type": "llm", "action": "keep"}, {"id": "t", "node_type": "tool", "tool": Object{"provider_name": "p", "tool_name": "fetch"}}}
	p := Plan{Mode: "advanced-chat", Nodes: nodes, Topology: "topology", StartInputs: []Object{{"variable": "in", "label": "输入"}}}
	r := Request{Instruction: "  test  ", IdealOutput: "formal", Current: &Graph{Nodes: []Object{{"id": "m", "data": Object{"title": "keep me"}}}}}
	tool := Tool{Kind: "mcp", Name: "fetch", Provider: "p", Parameters: []Object{
		{"name": "where", "required": true},
		{"name": "size", "form": "form", "type": "number", "default": 0, "options": []Object{{"value": 1}, {"value": 2}}},
	}, Input: json.RawMessage(`{"type":"object","properties":{"where":{"type":"string"}}}`)}
	b := NewBuilder(p, r, "provider", "name", "chat", "whole catalogue", []Tool{tool})
	if b.Keep(nodes[0]) || !b.Keep(nodes[1]) {
		t.Fatal("only an existing node can be retained")
	}
	for i, n := range nodes {
		sys, user := b.Prompts(n)
		if !strings.HasPrefix(sys, builderHead+builderSnippets[text(n["node_type"])]) || !strings.Contains(user, chatModeSection) || !strings.Contains(user, "# User instruction\n\ntest\n\n# Ideal output\n\nformal\n\n") || !strings.Contains(user, "# Normalized plan and topology\n\ntopology\n\n") {
			t.Fatalf("lost target context for %s", n["id"])
		}
		for want, parts := range [][]string{
			{"- variable='in'  label='输入'  type='paragraph'"},
			{"provider=provider, name=name, mode=chat", `{"title":"keep me"}`},
			{`"tool_name":"fetch"`, "- where: string, form=llm, required", `options=["1","2"]; default=0`, "Declared MCP input schema:\n{\"type\": \"object\", \"properties\":", toolChannels},
		} {
			for _, part := range parts {
				if strings.Contains(user, part) != (want == i) {
					t.Errorf("node %d wrong scope for %q", i, part)
				}
			}
		}
		if strings.Contains(user, "whole catalogue") {
			t.Fatal("selected tool should be isolated")
		}
	}
}

func TestBuilderToolChannels(t *testing.T) {
	api := Tool{Kind: "api", Provider: "api", Name: "export", Label: "Export", Responses: provider.ResponseContracts{State: "declared", Schemas: []provider.ResponseSchema{{Status: "200", MediaType: "application/json", Schema: Object{"type": "array"}}}}}
	plugin := Tool{Kind: "builtin", Provider: "local", Name: "lookup", Output: Object{"description": "private sibling"}}
	p := Plan{Nodes: []Object{
		{"id": "a", "node_type": "tool", "tool": Object{"provider_name": "api", "tool_name": "export"}},
		{"id": "b", "node_type": "tool", "tool": Object{"provider_name": "local", "tool_name": "lookup"}},
		{"id": "out", "node_type": "code"},
	}, Edges: []Object{{"source": "a", "target": "out"}}}
	b := NewBuilder(p, Request{}, "", "", "", "", []Tool{api, plugin})
	system, user := b.Prompts(p.Nodes[2])
	if !strings.HasSuffix(system, apiCodeRules) || !strings.Contains(user, `"response_body_transport":"text"`) || strings.Contains(user, "sibling") || strings.Contains(system, "Export") {
		t.Fatal("incorrect API channel or leaked sibling")
	}
	if sys, _ := b.Prompts(p.Nodes[0]); strings.Contains(sys, apiCodeRules) {
		t.Fatal("applied Code rules to Tool")
	}
	plugin.Output = Object{"description": strings.Repeat("大", 8000)}
	sources := make([]toolSource, 10)
	for i := range sources {
		sources[i] = toolSource{"b", &plugin}
	}
	ctx := toolSection(sources, false)
	if len(ctx) > 16000 || !strings.Contains(ctx, `"omitted_upstream_tool_nodes":2`) || strings.Count(ctx, `"output_schema_state":"oversized"`) != 8 {
		t.Fatal("plugin channel budget", len(ctx))
	}
}
