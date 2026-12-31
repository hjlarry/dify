package fragment

import (
	"slices"
	"strings"
	"testing"
)

// spec: workflow-point-and-talk/check-references-at-completion
func TestSnapshotCompletionRepair(t *testing.T) {
	c := Canvas{Nodes: []Summary{
		{ID: "s", Kind: "start", Outputs: []string{"q", "b", "c", "d", "e"}},
		{ID: "x", Kind: "llm"},
		{ID: "e", Kind: "answer", References: [][]string{{"x", "text"}}},
		{ID: "i", Kind: "iteration"},
		{ID: "child", Kind: "iteration-start", Parent: "i"},
	}, Links: []Link{{"s", "x", "source"}}}
	snap := NewSnapshot(c, true)
	if msg := snap.completionIssue([]Operation{{Kind: "delete", ID: "child"}}); !strings.Contains(msg, "automatic entry") {
		t.Fatal(msg)
	}
	if msg := snap.completionIssue([]Operation{edgeOp("s", "i.start")}); msg != "" {
		t.Fatal(msg)
	}
	if msg := snap.completionIssue([]Operation{edgeOp("s", "unknown")}); !strings.Contains(msg, "Unknown node or alias") {
		t.Fatal(msg)
	}
	s, err := NewSession(Request{Canvas: c}, EditorOptions{Chat: true}, Resolver{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Finish("{}", false); err == nil {
		t.Fatal("empty edit accepted")
	}
	if _, _, err := s.Accept([]Operation{{Kind: "delete", ID: "x"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Finish("{}", false); err == nil || !strings.Contains(err.Error(), `["s", ["q", "b", "c", "d"]]`) {
		t.Fatal(err)
	}
	for _, body := range []string{"same {{#x.text#}}", "now {{#s.q#}}"} {
		plan, _, err := s.Accept([]Operation{{Kind: "update", ID: "e", Config: Object{"answer": body}}})
		if err != nil || plan.Changes != nil {
			t.Fatal(err)
		}
		if _, err := s.Finish("{}", false); (err != nil) != strings.Contains(body, "x.text") {
			t.Fatal(body, err)
		}
	}
	if _, err := s.Finish("{}", true); err == nil {
		t.Fatal("unrepaired operation")
	}
	p, err := s.Finish(`{"clarification":"Which output?"}`, true)
	if err != nil || p.Clarification == "" || len(p.Operations) != 0 || len(p.Dependencies) != 0 || p.Changes != nil {
		t.Fatal(p, err)
	}
}

func TestCanvasSessionRepair(t *testing.T) {
	draft := Draft{Nodes: []Node{sampleNode("s", "start", "")}}
	s, err := NewSession(Request{Draft: &draft}, EditorOptions{Model: Model{"p", "n"}}, Resolver{})
	if err != nil {
		t.Fatal(err)
	}
	group := []Operation{{Kind: "llm", ID: "m", Prompt: "hello"}, edgeOp("s", "m")}
	first, steps, err := s.Accept(group)
	if err != nil || !slices.Equal(steps, []string{"llm"}) || first.Changes == nil || len(first.Changes.Nodes) != 1 {
		t.Fatal(first, err)
	}
	if _, _, err := s.Accept(group); err == nil || s.Count() != 2 {
		t.Fatal("replayed accepted edits")
	}
	info, _ := s.Lookup("inspect_node", Object{"node_id": "m"})
	if obj(obj(info)["node"])["id"] != first.Changes.Nodes[0].ID {
		t.Fatal(info)
	}
	if _, _, err := s.Accept([]Operation{{Kind: "end", ID: "end", Inputs: []Input{{Name: "result", Source: "m", Output: "text"}}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Finish("{}", false); err == nil || !strings.Contains(err.Error(), "unreachable") {
		t.Fatal(err)
	}
	p, steps, err := s.Accept([]Operation{edgeOp("m", "end")})
	if err != nil || len(steps) != 0 || len(p.Operations) != 4 || len(p.Changes.Links) != 1 || len(first.Operations) != 2 {
		t.Fatal(p, err)
	}
	final, err := s.Finish("{}", false)
	if err != nil || final.Changes == nil || len(final.Changes.Nodes)+len(final.Changes.Links) != 0 {
		t.Fatal(final, err)
	}
	if _, ok := s.Lookup("list_models", Object{}); ok {
		t.Fatal("external lookup handled locally")
	}
	s.Close()
	if v, _ := s.Lookup("read_file", Object{"path": "/canvas.json"}); v != FileUnavailable {
		t.Fatal("files retained")
	}
}
