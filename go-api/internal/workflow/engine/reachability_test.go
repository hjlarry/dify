package engine

import (
	"slices"
	"testing"
)

func TestReachabilityRemembersFirstDecision(t *testing.T) {
	p := newPlan("s")
	for id, kind := range map[string]Execution{"s": Root, "if": Branch, "late": Branch, "left": Executable, "right": Executable, "live": Response, "unused": Response, "disconnected": Response} {
		p.add(Node{ID: id, Definition: Definition{Execution: kind}})
	}
	edges := []Edge{
		{"s0", "s", "if", "source"}, {"a", "if", "late", "true"}, {"b", "if", "right", "false"}, {"c", "late", "left", "true"}, {"d", "late", "unused", "false"}, {"l", "left", "live", "source"}, {"r", "right", "live", "source"},
	}
	for _, e := range edges {
		p.outgoing[e.Source] = append(p.outgoing[e.Source], e)
	}
	r := newReachability(p)
	if len(r.advance(Edge{}, Unknown)) != 0 || !r.skipped("disconnected") || r.skipped("sys") {
		t.Fatal("initial reachability")
	}
	// The consumer must remember early decisions from a nested branch.
	if len(r.advance(edges[4], Skipped)) != 0 || len(r.advance(edges[4], Taken)) != 0 || len(r.advance(edges[3], Taken)) != 0 {
		t.Fatal("branch reached too early")
	}
	if len(r.advance(edges[2], Skipped)) != 0 || r.skipped("live") || !r.skipped("right") {
		t.Fatal("skipped a shared suffix")
	}
	if got := r.advance(edges[1], Taken); !slices.Equal(got, []string{"live"}) || !r.skipped("unused") {
		t.Error(got)
	}
	if len(r.advance(edges[3], Taken)) != 0 || len(r.waiting) != 0 {
		t.Error("duplicate activation")
	}
}

func TestReplyWaitsOnlyForRelevantWriters(t *testing.T) {
	p := newPlan("s")
	p.add(Node{ID: "s", Definition: Definition{Execution: Root}})
	p.add(Node{ID: "set", writes: [][2]string{{"conversation", "topic"}}})
	for _, id := range []string{"z", "a", "topic"} {
		p.add(Node{ID: id, Definition: Definition{Execution: Response}, selectors: []Selector{{"conversation", id, "field"}}})
	}
	p.outgoing["s"] = []Edge{{"0", "s", "set", "source"}}
	p.outgoing["set"] = []Edge{{"1", "set", "topic", "source"}, {"2", "set", "a", "source"}, {"3", "set", "z", "source"}}
	r := newReachability(p)
	if got := r.advance(Edge{}, Unknown); !slices.Equal(got, []string{"a", "z"}) {
		t.Fatal(got)
	}
	if got := r.advance(p.outgoing["set"][0], Taken); !slices.Equal(got, []string{"topic"}) {
		t.Fatal(got)
	}
}
