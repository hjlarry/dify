package fragment

import (
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func edgeOp(a, b string) Operation { return Operation{Kind: "link", ID: a, Target: b} }

func editing(t *testing.T, d Draft) editState {
	t.Helper()
	s, err := beginEdits(d, EditorOptions{Model: Model{"p", "n"}})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestCanvasAtomicEdits(t *testing.T) {
	d := Draft{Nodes: []Node{sampleNode("s", "start-placeholder", "")}}
	s := editing(t, d)
	group := []Operation{
		{Kind: "input", ID: "s", Fields: []Field{{"question", "string"}}},
		{Kind: "end", ID: "e", Inputs: []Input{{Name: "age", Source: "m", Output: "age"}}},
		{Kind: "llm", ID: "m", Prompt: "{{#s.question#}}", Fields: []Field{{"z", "string"}, {"age", "integer"}}},
		edgeOp("s", "m"), edgeOp("m", "e"), edgeOp("m", "e"),
		{Kind: "add_variable", ID: "env", Config: Object{"scope": "environment", "name": "x", "value_type": "number"}},
	}
	if err := s.Apply(append(slices.Clone(group), Operation{Kind: "delete", ID: "s"})); err == nil {
		t.Fatal("deleted entry")
	}
	if len(s.nodes) != 1 || len(s.links)+len(s.aliases)+len(s.environment)+len(s.placements)+len(s.created) != 0 || s.nodes["s"].Kind() != "start-placeholder" {
		t.Fatal("rejected group left mutations")
	}
	if err := s.Apply(group); err != nil {
		t.Fatal(err)
	}
	m, e := s.resolve("m"), s.resolve("e")
	if uuid.Validate(m) != nil || len(s.links) != 2 || s.links[1] != (Link{m, e, "source"}) || len(s.environment) != 1 || s.nodes["s"].Kind() != "start" || d.Nodes[0].Kind() != "start-placeholder" {
		t.Fatal(s.links)
	}
	if s.nodes[m].Data["structured_output_switch_on"] != true || !slices.Equal(s.nodes[e].references()[0], []string{m, "structured_output", "age"}) {
		t.Fatal(s.nodes[e])
	}
	if err := s.Apply(group); err == nil || s.resolve("m") != m {
		t.Fatal("accepted duplicate alias")
	}
	old := jsonText(s.nodes[m])
	if err := s.Apply([]Operation{{Kind: "update", ID: "m", NodeType: "llm", Config: Object{"model": Object{"provider": "other"}}}, {Kind: "unlink", ID: "no", Target: "x"}}); err == nil || jsonText(s.nodes[m]) != old {
		t.Fatal("nested mutation leaked")
	}
}

func TestCanvasContainerEdits(t *testing.T) {
	s := editing(t, Draft{Nodes: []Node{sampleNode("src", "code", "")}})
	s.nodes["src"].Data["outputs"] = Object{"rows": Object{"type": "array[number]"}}
	if err := s.Apply([]Operation{
		{Kind: "node", ID: "i", NodeType: "iteration", Config: Object{"iterator_selector": arrayOf("src", "rows"), "output_selector": arrayOf("render", "text")}},
		{Kind: "node", ID: "render", NodeType: "template-transform"},
		{Kind: "link", ID: "i", Target: "render", Handle: "start"},
	}); err != nil {
		t.Fatal(err)
	}
	id, child := s.resolve("i"), s.resolve("render")
	if s.resolve("i.start") != id+"start" || s.nodes[child].Parent != id || s.links[0] != (Link{id + "start", child, "source"}) {
		t.Fatal(s.links)
	}
	data := s.nodes[id].Data
	if data["iterator_input_type"] != "array[number]" || data["output_type"] != "array[string]" || !slices.Equal(pathParts(data["output_selector"]), []string{child, "output"}) {
		t.Fatal(data)
	}
	if err := s.Apply([]Operation{{Kind: "delete", ID: "i.start"}}); err == nil {
		t.Fatal("entry removed independently")
	}
	if err := s.Apply([]Operation{{Kind: "delete", ID: "i.start"}, {Kind: "delete", ID: "i"}, {Kind: "delete", ID: "render"}}); err != nil || len(s.nodes) != 1 || len(s.links) != 0 {
		t.Fatal(err)
	}
	if err := s.Apply([]Operation{{Kind: "node", ID: "i", NodeType: "iteration"}}); err == nil {
		t.Fatal("reused alias")
	}
}

func TestCanvasLoopCollection(t *testing.T) {
	s := editing(t, Draft{Nodes: []Node{sampleNode("l", "loop", ""), sampleNode("a", "assigner", "l"), sampleNode("t", "tool", ""), sampleNode("m", "llm", "")}})
	s.nodes["l"].Data["loop_variables"] = []any{Object{"label": "lines", "var_type": "array[string]"}}
	s.nodes["a"].Data["items"] = []any{Object{"operation": "append", "input_type": "variable", "value": arrayOf("t", "text"), "variable_selector": arrayOf("l", "lines")}}
	s.nodes["m"].Data["prompt_template"] = []any{Object{"text": "summarize {{#t.text#}}"}}
	op := Operation{Kind: "link", ID: "a", Target: "t", Parent: "l", Config: Object{"collect_via": "a"}}
	s.links = []Link{{"m", "t", "source"}}
	if err := s.Apply([]Operation{op}); err == nil || !strings.Contains(err.Error(), "Unlink first") {
		t.Fatal(err)
	}
	if err := s.Apply([]Operation{{Kind: "unlink", ID: "m", Target: "t"}, op}); err != nil {
		t.Fatal(err)
	}
	if s.nodes["t"].Parent != "l" || !slices.Equal(s.nodes["m"].references()[0], []string{"l", "lines"}) {
		t.Fatal(s.nodes)
	}
}

func TestCanvasOperationOrder(t *testing.T) {
	s := editing(t, Draft{})
	ops, err := Operations("apply_edits", `{"operations":[{"kind":"node","node_type":"code","id":"c","config":{"outputs":{"z":{"type":"number"},"a":{"type":"boolean"}}}}]}`)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Apply(ops); err != nil {
		t.Fatal(err)
	}
	if names := outputs(*s.nodes[s.resolve("c")]).names; !slices.Equal(names, []string{"z", "a"}) {
		t.Fatal(names)
	}
	ops, err = Operations("emit_operation", `{"kind":"update","node_type":"code","id":"c","config":{"outputs":{"q":{},"b":{},"a":{}}}}`)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Apply(ops); err != nil {
		t.Fatal(err)
	}
	if names := outputs(*s.nodes[s.resolve("c")]).names; !slices.Equal(names, []string{"q", "b", "a"}) {
		t.Fatal(names)
	}
}
