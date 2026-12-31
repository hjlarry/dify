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

// spec: workflow-point-and-talk/discover-workspace-knowledge-bases-for-retrieval
// spec: workflow-point-and-talk/validate-unconnected-branches-and-duplicate-end-outputs
func TestCanvasCompletionRequirements(t *testing.T) {
	d := Draft{Nodes: []Node{sampleNode("s", "start", ""), sampleNode("end", "end", "")}}
	outputs := []any{Object{"variable": "result", "value_selector": arrayOf("s", "input")}}
	d.Nodes[0].Outputs = []string{"input"}
	d.Nodes[1].Data["outputs"] = outputs
	e, err := NewEditor(d, EditorOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err = e.Apply([]Operation{
		{Kind: "node", NodeType: "question-classifier", ID: "router", Config: Object{"classes": []any{Object{"id": "beta"}}}},
		{Kind: "node", NodeType: "human-input", ID: "review", Config: Object{"user_actions": []any{Object{"id": "approve"}}}},
		{Kind: "node", NodeType: "http-request", ID: "fetch", Config: Object{"error_strategy": "fail-branch"}},
		{Kind: "node", NodeType: "knowledge-retrieval", ID: "search", Config: Object{"dataset_ids": []any{}}},
		{Kind: "node", NodeType: "end", ID: "more", Config: Object{"outputs": outputs}},
	}); err != nil {
		t.Fatal(err)
	}
	problems := strings.Join(e.Issues(), "\n")
	for _, want := range []string{"branch 'beta'", "branch 'approve'", "branch '__timeout'", "branch 'fail-branch'", "duplicate End output variable 'result'", "select at least one knowledge base"} {
		if !strings.Contains(problems, want) {
			t.Fatal(want, problems)
		}
	}
	if err = e.Apply([]Operation{{Kind: "update", NodeType: "knowledge-retrieval", ID: "search", Config: Object{"dataset_ids": []any{"library"}}}}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(e.Issues(), "\n"), "select at least one knowledge base") {
		t.Fatal(e.Issues())
	}
}

// spec: workflow-point-and-talk/update-loop-state-and-evaluate-exit-conditions
func TestCanvasLoopReadOrder(t *testing.T) {
	d := Draft{Nodes: []Node{
		sampleNode("s", "start", ""), sampleNode("l", "loop", ""), sampleNode("entry", "loop-start", "l"),
		sampleNode("m", "llm", "l"), sampleNode("assign", "assigner", "l"), sampleNode("end", "end", ""),
	}, Links: []Link{{"s", "l", "source"}, {"entry", "m", "source"}, {"m", "assign", "source"}, {"l", "end", "source"}}}
	initial := Object{"label": "first", "var_type": "string", "value_type": "constant", "value": "start"}
	next := Object{"label": "next", "var_type": "string", "value_type": "variable", "value": arrayOf("l", "first")}
	loop := Object{"start_node_id": "entry", "loop_count": 5, "logical_operator": "and", "loop_variables": []any{initial, next}, "break_conditions": []any{
		Object{"variable_selector": arrayOf("l", "next"), "comparison_operator": "not empty"}, Object{"variable_selector": arrayOf("m", "text"), "comparison_operator": "not empty"},
	}}
	write := Object{"operation": "over-write", "variable_selector": arrayOf("l", "next"), "input_type": "variable", "value": arrayOf("m", "text")}
	check := func(want string) {
		t.Helper()
		e, err := NewEditor(d, EditorOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if err = e.Apply([]Operation{{Kind: "update", NodeType: "loop", ID: "l", Config: loop}, {Kind: "update", NodeType: "assigner", ID: "assign", Config: Object{"items": []any{write}}}}); err != nil {
			t.Fatal(err)
		}
		got := strings.Join(e.Issues(), "\n")
		if want == "" && got != "" || !strings.Contains(got, want) {
			t.Fatal(want, got)
		}
	}
	check("")
	loop["loop_variables"] = []any{next, initial}
	check("cannot read l.first")
	loop["loop_variables"] = []any{initial, next}
	next["value"] = arrayOf("m", "text")
	check("cannot read m.text")
	next["value"] = arrayOf("l", "first")
	write["variable_selector"] = arrayOf("l", "missing")
	check("assignment target l.missing")
	write["variable_selector"] = arrayOf("l", "next")
	write["value"] = arrayOf("unknown", "text")
	check("reads missing unknown.text")
}
