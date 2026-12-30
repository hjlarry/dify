package fragment

import (
	"slices"
	"testing"
)

func TestNodeOutputs(t *testing.T) {
	for _, tc := range []struct {
		data     Object
		expected []string
		key, typ string
	}{
		{Object{"type": "start", "variables": []any{Object{"variable": "n", "type": "number"}, Object{"variable": "f", "type": "file-list"}}}, []string{"n", "f"}, "f", "array[file]"},
		{Object{"type": "llm", "structured_output_switch_on": true, "error_strategy": "default-value"}, []string{"error_message", "error_type", "text", "reasoning_content", "usage", "structured_output"}, "structured_output", "object"},
		{Object{"type": "parameter-extractor", "parameters": []any{Object{"name": "result", "type": "number"}}}, []string{"result", "__is_success", "__reason"}, "__is_success", "number"},
		{Object{"type": "variable-aggregator", "advanced_settings": Object{"group_enabled": true, "groups": []any{Object{"group_name": "g"}}}}, []string{"g"}, "g", "any"},
		{Object{"type": "human-input", "inputs": []any{Object{"output_variable_name": "reply"}}}, []string{"reply", "__action_id", "__rendered_content"}, "reply", "string"},
		{Object{"type": "loop", "loop_variables": []any{Object{"label": "turn", "var_type": "number"}}}, []string{"turn"}, "turn", "number"},
		{Object{"type": "iteration"}, []string{"output"}, "output", "array[string]"},
		{Object{"type": "http-request"}, []string{"body", "status_code", "headers", "files"}, "status_code", "number"},
	} {
		n := Node{Data: tc.data}
		if p := outputs(n); !slices.Equal(p.names, tc.expected) || selectorType(n, []string{"n", tc.key}) != tc.typ {
			t.Fatalf("%s: %+v", n.Kind(), p)
		}
	}
}
func TestNodePortSchema(t *testing.T) {
	schema := Object{"properties": Object{"part": Object{"type": "object", "properties": Object{"values": Object{"type": "array", "items": Object{"type": []any{"null", "integer"}}}}}}}
	n := Node{Data: Object{"type": "tool", "output_schema": schema}, Outputs: []string{"custom", "text"}}
	if !slices.Equal(outputs(n).names, []string{"custom", "text", "json", "files", "part"}) || selectorType(n, []string{"n", "part", "values"}) != "array[number]" || selectorType(n, []string{"n", "part", "missing"}) != "" {
		t.Fatal(outputs(n))
	}
	n.Data = Object{"type": "llm", "structured_output": Object{"schema": schema}, "structured_output_enabled": true}
	if selectorType(n, []string{"n", "structured_output", "part", "values"}) != "array[number]" {
		t.Fatal(n)
	}
	for _, tc := range []struct {
		data Object
		want []string
	}{
		{Object{"type": "if-else", "cases": []any{Object{"case_id": "yes"}}, "error_strategy": "fail-branch"}, []string{"yes", "false", "fail-branch"}},
		{Object{"type": "question-classifier", "classes": []any{Object{"id": "c"}}}, []string{"c"}},
		{Object{"type": "human-input", "user_actions": []any{Object{"id": "ok"}}}, []string{"ok", "__timeout"}},
		{Object{"type": "tool", "error_strategy": "fail-branch"}, []string{"source", "fail-branch"}},
	} {
		if v := handles(Node{Data: tc.data, Handles: []string{"source", "fail-branch"}}); !slices.Equal(v, tc.want) {
			t.Fatal(v)
		}
	}
}

func TestDraftPortOrder(t *testing.T) {
	raw := []byte(`{"instruction":"edit","nodes":[],"links":[],"origin":{"x":0,"y":0},"draft":{"nodes":[{"id":"c","data":{"type":"code","outputs":{"z":{"type":"number"},"b":{},"a":{}}}},{"id":"t","data":{"type":"tool","output_schema":{"properties":{"z":{},"a":{}}}}}],"links":[]}}`)
	r, err := DecodeRequest(raw)
	if err != nil {
		t.Fatal(err)
	}
	n := r.Draft.Nodes[0]
	if names := outputs(n).names; !slices.Equal(names, []string{"z", "b", "a"}) {
		t.Fatal(names)
	}
	delete(obj(n.Data["outputs"]), "b")
	obj(n.Data["outputs"])["n"] = Object{}
	if names := outputs(n).names; !slices.Equal(names, []string{"z", "a", "n"}) {
		t.Fatal(names)
	}
	if names := outputs(r.Draft.Nodes[1]).names; !slices.Equal(names, []string{"text", "json", "files", "z", "a"}) {
		t.Fatal(names)
	}
	if _, err := DecodeRequest(append(raw, []byte("{}")...)); err == nil {
		t.Fatal("trailing data")
	}
}
