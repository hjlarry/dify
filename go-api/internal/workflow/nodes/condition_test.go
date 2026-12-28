package nodes

import (
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func TestConditionOperators(t *testing.T) {
	for _, row := range []struct {
		v     any
		op    string
		want  any
		match bool
	}{
		{"hello Go", "contains", "Go", true}, {"hello", "not contains", "hello", false}, {"hello", "start with", "he", true}, {"abc", "end with", "c", true},
		{nil, "is not", "test", false}, {true, "is", true, true}, {int64(0), "empty", nil, true}, {[]any{false}, "not empty", nil, true},
		{nil, "null", nil, true}, {"", "not null", nil, true}, {nil, "exists", nil, false}, {nil, "not exists", nil, true},
		{int64(9007199254740993), "=", "9007199254740992", false}, {1.75, "≠", "1", true}, {int64(19), ">", "18.5", true}, {1.7, "<", "2", true},
		{int64(-1), "≥", "0", false}, {int64(-1), "≤", "-1", true}, {"ok", "in", []any{"hi", "ok"}, true}, {nil, "not in", []any{}, true},
		{[]any{true, false}, "all of", []any{false, true}, true}, {"abcdef", "all of", []any{"cd", "ef"}, true},
	} {
		if match, err := compare(row.v, row.op, row.want); err != nil || match != row.match {
			t.Error(row, match, err)
		}
	}
	for _, op := range []string{"contains", "start with", "is", "in", "all of", ">", "=", "bad"} {
		if _, err := compare(map[string]any{"field": "x"}, op, nil); err == nil {
			t.Error("accepted invalid comparison", op)
		}
	}
}

func TestFileConditionsAndShortCircuit(t *testing.T) {
	cfg := `{"nodes":[{"id":"s","data":{"type":"start"}},{"id":"condition","data":{"type":"if-else","conditions":[
 {"comparison_operator":"all of","variable_selector":["s","options"],"value":["true","0"]},
 {"comparison_operator":"contains","variable_selector":["s","docs"],"sub_variable_condition":{"logical_operator":"and","conditions":[{"key":"extension","comparison_operator":"is","value":"pdf"},{"key":"name","comparison_operator":"not contains","value":"hidden"}]}}]}}]}`
	p, err := (engine.Compiler{IsEntry: func(s string) bool { return s == "start" }, Resolve: func(data map[string]any) (engine.Definition, error) {
		exec := engine.Branch
		if data["type"] == "start" {
			exec = engine.Root
		}
		return engine.Definition{Type: data["type"].(string), Version: "1", Execution: exec}, nil
	}}).Compile([]byte(cfg), "")
	if err != nil {
		t.Fatal(err)
	}
	n, _ := p.Node("condition")
	pool := engine.NewPool()
	evaluate := func() (engine.Result, error) {
		return IfElse(t.Context(), engine.Invocation{Node: n, Variables: pool}, nil)
	}
	if _, err = evaluate(); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatal(err)
	}
	if err = pool.Set(engine.Selector{"s", "options"}, []bool{true}); err != nil {
		t.Fatal(err)
	}
	if r, err := evaluate(); err != nil || r.Handle != "false" {
		t.Fatal(r, err)
	}
	if err = pool.Set(engine.Selector{"s", "options"}, []bool{true, false}); err != nil {
		t.Fatal(err)
	}
	file := engine.File{TransferMethod: "local_file", Type: "document", Reference: "test", Filename: "a.pdf", Extension: ".pdf"}
	other := file
	other.Extension = "csv"
	for _, name := range []string{"b.csv", "hidden.csv"} {
		other.Filename = name
		if err = pool.Set(engine.Selector{"s", "docs"}, []engine.File{file, other}); err != nil {
			t.Fatal(err)
		}
		if r, err := evaluate(); err != nil || (r.Handle == "true") != (name == "b.csv") {
			t.Fatal(r, err)
		}
	}
}
