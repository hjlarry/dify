package fragment

import (
	"slices"
	"testing"
)

func TestDraftPreview(t *testing.T) {
	s := editing(t, Draft{Nodes: []Node{sampleNode("s", "start", ""), sampleNode("b", "llm", "")}})
	prev := s.draftGraph
	apply := func(ops ...Operation) {
		t.Helper()
		if err := s.Apply(ops); err != nil {
			t.Fatal(err)
		}
	}
	empty := func(c Changes) {
		t.Helper()
		if jsonText(c) != jsonText(emptyChanges()) {
			t.Fatal(c)
		}
	}
	apply(Operation{Kind: "move", ID: "b", Target: "s", DX: 12}, edgeOp("s", "b"), edgeOp("b", "late"),
		Operation{Kind: "add_variable", ID: "env", Config: Object{"scope": "environment", "name": "key", "value_type": "number"}})
	empty(s.changes(&prev, false))
	apply(Operation{Kind: "node", ID: "late", NodeType: "llm"}, edgeOp("late", "b"))
	empty(s.changes(&prev, false))
	apply(Operation{Kind: "unlink", ID: "late", Target: "b"})
	c := s.changes(&prev, false)
	if len(c.Nodes) != 1 || len(c.Placements) != 2 || len(c.Links) != 2 || len(c.Environment) != 1 {
		t.Fatal(c)
	}
	empty(s.changes(&prev, false))
	apply(Operation{Kind: "update", ID: "late", NodeType: "llm", Title: "updated"})
	if c.Nodes[0].Data["title"] == "updated" {
		t.Fatal("changed already published data")
	}
	if ch := s.changes(&prev, false); len(ch.Nodes) != 1 || ch.Nodes[0].Data["title"] != "updated" || len(ch.Environment) != 0 || len(ch.Placements) != 0 {
		t.Fatal(ch)
	}
	apply(Operation{Kind: "delete", ID: "late"})
	empty(s.changes(&prev, false))
	if ch := s.changes(&prev, true); !slices.Equal(ch.Removed, []string{s.resolve("late")}) || len(ch.Unlinked) != 1 {
		t.Fatal(ch)
	}
	empty(s.changes(&prev, true))
}

func TestDraftRouteGuards(t *testing.T) {
	s := editing(t, Draft{Nodes: []Node{
		sampleNode("s", "start", ""), sampleNode("e", "end", ""), sampleNode("inner", "code", "loop"), sampleNode("a", "llm", ""), sampleNode("f", "code", ""), sampleNode("b", "if-else", ""),
	}})
	s.failures["f"] = true
	for _, l := range []Link{{"s", "u", "source"}, {"u", "a", "source"}, {"s", "inner", "source"}, {"a", "s", "source"}, {"e", "a", "source"}, {"f", "a", "source"}, {"b", "a", "source"}} {
		if s.routeIssue(l) == "" {
			t.Fatal(l)
		}
	}
	if reason := s.routeIssue(Link{"b", "a", "false"}); reason != "" {
		t.Fatal(reason)
	}
	if cyclic([]Link{{"a", "b", "x"}, {"a", "b", "y"}}) || !cyclic([]Link{{"a", "a", "source"}}) {
		t.Fatal("cycle classification")
	}
}
