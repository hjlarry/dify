package fragment

import (
	"strings"
	"testing"
)

func sampleNode(id, kind, parent string) Node {
	return Node{ID: id, Parent: parent, Data: Object{"type": kind, "title": id}, Outputs: []string{}, Handles: []string{}}
}

func inspectDraft(t *testing.T, chat bool) draftGraph {
	t.Helper()
	d := Draft{Nodes: []Node{sampleNode("m", "llm", ""), sampleNode("i", "iteration", ""), sampleNode("entry", "iteration-start", "i"), sampleNode("inner", "template-transform", "i"), sampleNode("peer", "llm", "i"), sampleNode("outer", "end", "")},
		Links:        []Link{{"m", "i", "source"}, {"entry", "inner", "source"}, {"i", "outer", "source"}},
		Environment:  []Variable{{Name: "key", Type: "string", Value: "never"}},
		Conversation: []Variable{{Name: "turn", Type: "number", Value: 1}}}
	d.Nodes[0].Data["structured_output_enabled"] = true
	d.Nodes[0].Data["structured_output"] = Object{"schema": Object{"properties": Object{"quality": Object{"type": "integer"}}}}
	d.Nodes[3].Data["template"] = "{{#i.item#}} {{#m.text#}}"
	d.Nodes[3].Data["desc"] = "Straße"
	d.Nodes[3].Data["token"] = "never"
	g, err := newGraph(d, chat)
	if err != nil {
		t.Fatal(err)
	}
	d.Nodes[3].Data["template"] = "changed"
	return g
}

// spec: workflow-point-and-talk/inspect-available-variables-and-search-distant-nodes
// spec: workflow-point-and-talk/inspect-redacted-node-configuration-before-editing
func TestDraftInspection(t *testing.T) {
	g := inspectDraft(t, true)
	if g.ExistingType("i.start") != "iteration-start" || obj(g.Inspect("i.start", false)["node"])["id"] != "entry" {
		t.Fatal("alias")
	}
	if g.Inspect("inner", false)["config"] != nil || g.Inspect("no", true)["error"] == nil {
		t.Fatal("config access")
	}
	if r := g.Inspect("inner", true); strings.Contains(jsonText(r), "never") || !strings.Contains(jsonText(r), "{{#i.item#}}") {
		t.Fatal(r)
	}
	if r := g.Find("m", "text"); jsonText(r) != `{"matches":[{"consumer":"inner","selector":["m","text"]}],"more":false}` {
		t.Fatal(r)
	}
	if r := g.Search("strasse", " TEMPLATE-transform ", 0); r["total"] != 1 {
		t.Fatal(r)
	}
	if _, err := newGraph(Draft{Nodes: []Node{sampleNode("d", "llm", ""), sampleNode("d", "end", "")}}, false); err == nil {
		t.Fatal("duplicate IDs")
	}
}

// spec: workflow-point-and-talk/inspect-available-variables-and-search-distant-nodes
func TestDraftScopes(t *testing.T) {
	g := inspectDraft(t, true)
	inspect := func(id, parent string, includes, excludes []string) {
		t.Helper()
		got := jsonText(g.Variables(id, parent))
		for _, value := range includes {
			if !strings.Contains(got, value) {
				t.Fatalf("missing %s in %s", value, got)
			}
		}
		for _, value := range excludes {
			if strings.Contains(got, value) {
				t.Fatalf("unexpected %s in %s", value, got)
			}
		}
	}
	inspect("inner", "", []string{`["sys","query"]`, `["i","item"]`, `["i","index"]`, `["conversation","turn"]`, `["env","key"]`, `["m","structured_output","quality"]`}, []string{"peer", "never", `["i","output"]`})
	inspect("", "i", []string{"peer", "inner"}, []string{"entry"})
	inspect("outer", "", []string{`["i","output"]`}, []string{"inner", "peer", `["i","item"]`})
	g.chat = false
	inspect("", "", []string{"key"}, []string{"conversation", "query", "never"})
	if g.Variables("bad", "")["error"] == nil || g.Variables("", "outer")["error"] == nil {
		t.Fatal("unknown scope")
	}
	g.links = append(g.links, Link{"outer", "m", "source"})
	if len(g.incoming().ancestors("m")) != 3 {
		t.Fatal("cycle")
	}
}

func TestDraftReads(t *testing.T) {
	g := inspectDraft(t, false)
	n := g.nodes["i"]
	n.Data["type"] = "loop"
	variable := func(name, source string) Object {
		return Object{"label": name, "value_type": "variable", "value": arrayOf("i", source)}
	}
	n.Data["loop_variables"] = []any{variable("a", "b"), variable("b", "a")}
	n.Data["break_conditions"] = []any{Object{"variable_selector": arrayOf("inner", "output")}}
	if r := g.reads(n); len(r) != 3 || r[0].local || !r[1].local || !r[2].local {
		t.Fatal(r)
	}
	a := sampleNode("assign", "assigner", "i")
	a.Data["items"] = []any{Object{"variable_selector": arrayOf("i", "a"), "input_type": "variable", "value": arrayOf("i", "a")}}
	if r := g.reads(&a); len(r) != 1 || r[0].local || r[0].path[1] != "a" {
		t.Fatal(r)
	}
}
