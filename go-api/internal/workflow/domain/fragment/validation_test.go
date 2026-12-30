package fragment

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestCanvasValidationBaseline(t *testing.T) {
	d := Draft{Nodes: []Node{sampleNode("s", "start", ""), sampleNode("a", "llm", "")}}
	e, err := NewEditor(d, EditorOptions{})
	if err != nil || len(e.Issues()) != 0 {
		t.Fatal(err)
	}
	if err := e.Apply([]Operation{edgeOp("a", "a"), edgeOp("a", "missing"), {Kind: "update", NodeType: "llm", ID: "a", Config: Object{"prompt_template": []any{Object{"role": "user", "text": "private {{#sys.query#}} {{#env.x#}} {{#s.bad#}}"}}}}}); err != nil {
		t.Fatal(err)
	}
	issues := strings.Join(e.Issues(), "\n")
	for _, want := range []string{"Unknown node or alias: missing", "Cycle through a", "sys.query requires Chatflow", "unknown environment variable env.x", "unknown output s.bad", "Use update."} {
		if !strings.Contains(issues, want) {
			t.Fatal(want, issues)
		}
	}
	for _, omit := range []string{"Missing end", "unreachable from Start", "private"} {
		if strings.Contains(issues, omit) {
			t.Fatal(issues)
		}
	}
	if c := e.Changes(false); len(c.Nodes)+len(c.Links) != 0 {
		t.Fatal(c)
	}
}

func TestCanvasBranchAndToolDiagnostics(t *testing.T) {
	d := Draft{Nodes: []Node{sampleNode("s", "start", ""), sampleNode("e", "end", "")}}
	e, err := NewEditor(d, EditorOptions{Tool: func(Operation) (Object, error) {
		return Object{"tool_parameters": Object{"query": nil}, "paramSchemas": []any{Object{"name": "query", "required": true, "form": "llm"}}}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	group := []Operation{{Kind: "fail", ID: "bad"}, {Kind: "node", NodeType: "if-else", ID: "b", Config: Object{"cases": []any{Object{"case_id": "a"}, Object{"case_id": "a"}}}},
		{Kind: "tool", ID: "t"}, edgeOp("s", "b"), edgeOp("s", "t"), {Kind: "link", ID: "b", Target: "bad", Handle: "a"}, {Kind: "link", ID: "b", Target: "t", Handle: "a"}}
	if err := e.Apply(group); err != nil {
		t.Fatal(err)
	}
	issues := strings.Join(e.Issues(), "\n")
	for _, want := range []string{"duplicate branch handles", "branch 'false'", "separate success branch", "also reaches success", "bypasses the decision", "missing tool input query"} {
		if !strings.Contains(issues, want) {
			t.Fatal(want, issues)
		}
	}
}

func TestCanvasInvalidDraftData(t *testing.T) {
	n := sampleNode("x", "if-else", "")
	n.Data["cases"] = []any{nil}
	if _, err := NewEditor(Draft{Nodes: []Node{n}}, EditorOptions{}); err == nil || err.Error() != "Malformed initial canvas data." {
		t.Fatal(err)
	}
	e, err := NewEditor(Draft{}, EditorOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Apply([]Operation{{Kind: "node", ID: "x", NodeType: "if-else", Config: Object{"cases": []any{nil}}}}); err != nil || !strings.Contains(jsonText(e.Validate()), "Malformed node configuration") {
		t.Fatal(err)
	}
}

func TestCanvasValidationLimits(t *testing.T) {
	e, err := NewEditor(Draft{Nodes: []Node{sampleNode("s", "start", ""), sampleNode("n", "template-transform", "")}}, EditorOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var tokens []string
	for i := range 48 {
		tokens = append(tokens, fmt.Sprintf("{{#unknown%d.%s#}}", i, strings.Repeat("字", 410)))
	}
	if err := e.Apply([]Operation{{Kind: "update", ID: "n", NodeType: "template-transform", Config: Object{"template": strings.Join(tokens, " ")}}}); err != nil {
		t.Fatal(err)
	}
	issues := e.Issues()
	if len(issues) != 32 || slices.ContainsFunc(issues, func(v string) bool { return utf8.RuneCountInString(v) > 400 }) {
		t.Fatal(len(issues))
	}
}

func TestCanvasAssignmentType(t *testing.T) {
	e, err := NewEditor(Draft{Nodes: []Node{sampleNode("s", "start", ""), sampleNode("m", "llm", "")}, Conversation: []Variable{{Name: "numbers", Type: "array[number]"}}}, EditorOptions{Chat: true})
	if err != nil {
		t.Fatal(err)
	}
	item := Object{"input_type": "variable", "operation": "append", "variable_selector": arrayOf("conversation", "numbers"), "value": arrayOf("m", "text")}
	if err := e.Apply([]Operation{{Kind: "node", ID: "a", NodeType: "assigner", Config: Object{"items": []any{item}}}, edgeOp("s", "m"), edgeOp("m", "a")}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(jsonText(e.Issues()), "cannot append string to array[number]") {
		t.Fatal(e.Issues())
	}
}
