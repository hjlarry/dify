package generation

import (
	"testing"
)

func TestAssemble(t *testing.T) {
	for _, kind := range []string{"iteration", "loop"} {
		old := Graph{Nodes: []Object{
			{"id": "a", "parentId": "p", "position": Object{"x": 21}, "data": Object{"title": "old", "type": "llm", "model": Object{"name": "first"}}},
			{"id": "b", "parentId": "removed", "positionAbsolute": Object{"x": 10}, "zIndex": 1002, "data": Object{"isInLoop": true, "loop_id": "removed", "type": "end"}},
		}, Edges: []Object{{"source": "pstart", "target": "a"}}}
		p := Plan{Nodes: []Object{
			{"id": "p", "node_type": kind, "label": "Parent"},
			{"id": "c", "node_type": "llm", "label": "Model", "parent": "Parent"},
			{"id": "a", "node_type": "llm", "action": "keep"},
			{"id": "b", "node_type": "end", "action": "keep"},
			{"id": "n", "node_type": "custom-note"},
		}, Edges: []Object{{"source": "p", "target": "b", "source_handle": "fail-branch", "targetHandle": "in"}}}
		cfg := map[string]Object{"c": {"title": "invented", "type": "false", "desc": "no", "selected": true}}
		g := NewBuilder(p, Request{Current: &old}, "", "", "", "", nil).Assemble(cfg)
		if len(g.Nodes) != 6 || g.Nodes[1]["id"] != "pstart" || g.Nodes[1]["type"] != "custom-"+kind+"-start" || g.Nodes[2]["parentId"] != "p" || g.Nodes[5]["type"] != "custom-note" {
			t.Fatal(g.Nodes)
		}
		if len(g.Edges) != 2 || g.Edges[1]["target"] != "a" || g.Edges[0]["sourceHandle"] != "fail-branch" || g.Edges[0]["targetHandle"] != "in" {
			t.Fatal(g.Edges)
		}
		data := obj(g.Nodes[2]["data"])
		if data["title"] != "Model" || data["type"] != "llm" || data["desc"] != "" || data["selected"] != nil || data["reasoning_format"] != "separated" || data[kind+"_id"] != "p" {
			t.Fatal(data)
		}
		kept := obj(g.Nodes[3]["data"])
		if kept["title"] != "old" || kept["reasoning_format"] != nil || g.Nodes[4]["parentId"] != nil || g.Nodes[4]["positionAbsolute"] != nil || obj(g.Nodes[4]["data"])["isInLoop"] != nil {
			t.Fatal(g.Nodes)
		}
		obj(kept["model"])["name"] = "changed"
		if obj(obj(old.Nodes[0]["data"])["model"])["name"] != "first" || cfg["c"]["title"] != "invented" || old.Nodes[1]["zIndex"] != 1002 {
			t.Fatal("draft or model reply was modified")
		}
	}
}

func TestHydrateTools(t *testing.T) {
	const provider = "00000000-1234-1234-1234-000000000001"
	tool := Tool{Kind: "api", Provider: provider, Name: "read", Parameters: []Object{
		{"name": "q", "form": "llm", "type": "string"},
		{"name": "n", "form": "form", "type": "number", "default": 0},
	}}
	p := Plan{Nodes: []Object{{"id": "s", "node_type": "start"}, {"id": "t", "node_type": "tool", "tool": Object{"provider_id": provider, "provider_type": "api", "tool_name": "read"}}}}
	b := NewBuilder(p, Request{}, "", "", "", "", []Tool{tool})
	for _, kind := range []string{"text-input", "paragraph", "select", "number", "file"} {
		cfg := map[string]Object{
			"s": {"variables": []Object{{"variable": "q", "type": kind}}},
			"t": {"provider_id": "fake", "plugin_id": "fake", "tool_parameters": Object{"q": Object{"type": "variable", "value": []any{"s", "q"}}, "n": 1, "not_defined": true}, "tool_configurations": Object{"q": "ignored"}},
		}
		g := b.Assemble(cfg)
		b.HydrateTools(g)
		d := obj(g.Nodes[1]["data"])
		params, form := obj(d["tool_parameters"]), obj(d["tool_configurations"])
		if d["provider_id"] != provider || d["plugin_id"] != nil || d["tool_node_version"] != "2" || len(params) != 1 || len(form) != 1 || obj(form["n"])["value"] != 0 {
			t.Fatal(d)
		}
		mixed := kind != "number" && kind != "file"
		if binding := obj(params["q"]); (binding["type"] == "mixed") != mixed || mixed && binding["value"] != "{{#s.q#}}" {
			t.Fatal(kind, binding)
		}
		if obj(obj(cfg["t"]["tool_parameters"])["q"])["type"] != "variable" {
			t.Fatal("rewrote original input")
		}
	}
}
