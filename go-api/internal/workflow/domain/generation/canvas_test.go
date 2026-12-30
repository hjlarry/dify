package generation

import (
	"slices"
	"testing"
)

func TestBranchHandles(t *testing.T) {
	const fail = "fail-branch"
	for _, c := range []struct {
		data      Object
		raw, want []string
	}{
		{Object{"type": "if-else", "cases": []Object{{"case_id": "hit"}}}, []string{"invented", "invented", "else"}, []string{"hit", "hit", "false"}},
		{Object{"type": "if-else"}, []string{"source", "source"}, []string{"true", "false"}},
		{Object{"type": "if-else", "error_strategy": fail}, []string{"unknown", "else"}, []string{"unknown", "false"}},
		{Object{"type": "question-classifier", "classes": []Object{{"id": "a", "name": "same"}, {"id": "b", "name": "same"}}}, []string{"same"}, []string{"same"}},
		{Object{"type": "question-classifier", "classes": []Object{{"id": "urgent", "name": "快"}, {"id": "other", "name": "Later"}}}, []string{"urgent_task", "快", "Later"}, []string{"urgent", "urgent", "other"}},
		{Object{"type": "human-input", "user_actions": []Object{{"id": "ok", "label": "Approve"}}}, []string{"approve", "on_timeout"}, []string{"ok", "__timeout"}},
		{Object{"type": "http-request", "error_strategy": fail}, []string{"success", "error", "random"}, []string{"source", fail, "random"}},
	} {
		var edges []Object
		for _, h := range c.raw {
			edges = append(edges, Object{"source": "s", "sourceHandle": h})
		}
		repairHandles([]Object{{"id": "s", "data": c.data}}, edges)
		var got []string
		for _, e := range edges {
			got = append(got, sourceHandle(e))
		}
		if !slices.Equal(got, c.want) {
			t.Error(c.raw, got, c.want)
		}
	}
}

func TestGeneratedCanvas(t *testing.T) {
	g := Graph{Nodes: []Object{
		{"id": "s", "data": Object{"type": "start"}},
		{"id": "end", "data": Object{"type": "end"}},
		{"id": "a"}, {"id": "b"}, {"id": "c", "data": Object{"type": "loop"}},
		{"id": "entry", "parentId": "c", "data": Object{"type": "loop-start"}, "position": Object{"x": 20, "y": 5}},
		{"id": "child", "parentId": "c"},
	}, Edges: []Object{
		{"source": "s", "target": "a"}, {"source": "s", "target": "b"},
		{"source": "a", "target": "end"}, {"source": "b", "target": "c"},
		{"source": "c", "target": "end"}, {"source": "c", "target": "end"},
		{"source": "entry", "target": "child"},
	}}
	g.canvas()
	for i, coords := range [][2]int{{80, 280}, {1040, 280}, {400, 280}, {400, 440}, {720, 280}, {20, 5}} {
		if pos := obj(g.Nodes[i]["position"]); pos["x"] != coords[0] || pos["y"] != coords[1] {
			t.Fatal(i, pos)
		}
	}
	if g.Nodes[5]["type"] != "custom-loop-start" || g.Nodes[6]["extent"] != "parent" || len(g.Edges) != 6 {
		t.Fatal(g)
	}
	if e := g.Edges[5]; e["id"] != "entry-source-child-target" || e["zIndex"] != 1002 || obj(e["data"])["loop_id"] != "c" {
		t.Fatal(e)
	}
	if g.Viewport["zoom"] != 0.7 || obj(g.Edges[1]["data"])["isInLoop"] != false {
		t.Fatal("bad canvas defaults")
	}
}
