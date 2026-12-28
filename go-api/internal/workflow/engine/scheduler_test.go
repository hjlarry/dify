package engine

import (
	"slices"
	"testing"
)

func TestScheduleInputDecisions(t *testing.T) {
	p := newPlan("s")
	edges := []Edge{
		{"a", "s", "first", "source"}, {"b", "s", "second", "source"},
		{"c", "first", "join", "source"}, {"d", "first", "join", "source"},
		{"e", "second", "join", "source"}, {"x", "unused", "join", "source"},
	}
	for _, e := range edges {
		p.outgoing[e.Source] = append(p.outgoing[e.Source], e)
	}
	s := newSchedule(p)
	if s.pop() != "s" || len(s.nodes) != 4 {
		t.Fatal("independent roots")
	}
	for i := range 2 {
		if _, err := s.decide(edges[i], Taken); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(s.ready, []string{"first", "second"}) {
		t.Fatal(s.ready)
	}
	s.pop()
	s.pop()
	for _, i := range []int{4, 3} {
		if _, err := s.decide(edges[i], Taken); err != nil || len(s.ready) != 0 {
			t.Fatal("early join")
		}
	}
	if _, err := s.decide(edges[3], Taken); err == nil || len(s.ready) != 0 {
		t.Fatal("duplicate accepted")
	}
	if _, err := s.decide(edges[2], Taken); err != nil || len(s.ready) != 1 || s.pop() != "join" {
		t.Fatal("live join")
	}
	if _, ok := s.edges["x"]; ok {
		t.Fatal("edge outside selected entry")
	}
	if other := newSchedule(p); len(other.ready) != 1 || other.edges["e"] != Unknown {
		t.Fatal("shared traversal state")
	}
}

func TestSkipPropagationReleasesJoinOnce(t *testing.T) {
	p := newPlan("root")
	edges := []Edge{
		{"a", "root", "if", "source"}, {"b", "root", "join", "source"},
		{"c", "if", "skip", "no"}, {"d", "if", "live", "yes"}, {"e", "if", "join", "no"},
		{"f", "skip", "child", "left"}, {"g", "skip", "child", "right"}, {"h", "child", "join", "source"},
	}
	for _, e := range edges {
		p.outgoing[e.Source] = append(p.outgoing[e.Source], e)
	}
	s := newSchedule(p)
	var trace []string
	emit := func(kind EventKind, e Edge) error { trace = append(trace, string(kind)+"/"+e.ID); return nil }
	if err := s.advance(Node{ID: s.pop()}, "source", emit); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(s.ready, []string{"if"}) {
		t.Fatal(s.ready)
	}
	if err := s.advance(Node{ID: s.pop(), Definition: Definition{Execution: Branch}}, "yes", emit); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(s.ready, []string{"join", "live"}) || s.nodes["child"].stage != bypassed || s.nodes["skip"].stage != bypassed {
		t.Fatal(s.ready)
	}
	if !slices.Equal(trace, []string{"GraphEdgeTaken/a", "GraphEdgeTaken/b", "GraphEdgeSkipped/c", "GraphEdgeSkipped/f", "GraphEdgeSkipped/g", "GraphEdgeSkipped/h", "GraphEdgeSkipped/e", "GraphEdgeTaken/d"}) {
		t.Fatal(trace)
	}
}
