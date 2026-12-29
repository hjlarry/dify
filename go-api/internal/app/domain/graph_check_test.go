package domain

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func checkIssues(t *testing.T, mode, raw string) []GraphIssue {
	t.Helper()
	var graph map[string]any
	d := json.NewDecoder(strings.NewReader(raw))
	d.UseNumber()
	if err := d.Decode(&graph); err != nil {
		t.Fatal(err)
	}
	return CheckGraph(graph, mode)
}

func TestGraphIssueLocations(t *testing.T) {
	issues := checkIssues(t, "workflow", `{"nodes":[null,{},{"id":"n"},{"id":"n","data":{}},{"id":"ans","data":{"type":"answer"}}],"edges":[true]}`)
	want := [][]any{{"nodes", 0}, {"nodes", 1, "id"}, {"nodes", "n", "data"}, {"nodes", 3, "id"}, {"edges", 0}}
	if len(issues) != len(want) {
		t.Fatal(issues)
	}
	for i, loc := range want {
		if issues[i].Code != "graph_invalid" || issues[i].Severity != "error" || !reflect.DeepEqual(issues[i].Loc, loc) {
			t.Fatal(i, issues[i])
		}
	}
	if issues[0].NodeID != nil || issues[3].NodeID == nil || *issues[3].NodeID != "n" {
		t.Fatal(issues)
	}
}

func TestGraphBranchAndOutputChecks(t *testing.T) {
	issues := checkIssues(t, "advanced-chat", `{"nodes":[
 {"id":"s","data":{"type":"start"}},
 {"id":"note","type":"custom-note","data":{}},
 {"id":"b","data":{"type":"if-else","conditions":[]}},
 {"id":"a","data":{"type":"end","outputs":[{"variable":"output","value_selector":["s","x"]}]}},
 {"id":"z","data":{"type":"end","outputs":[{"variable":" output ","value_selector":["s","y"]}]}}
 ],"edges":[{"id":"gone","source":"b","target":"note","sourceHandle":"bad"},{"source":"b","target":"z","sourceHandle":"true"}]}`)
	codes := make([]string, len(issues))
	for i, item := range issues {
		codes[i] = item.Code
	}
	if !slices.Equal(codes, []string{"mode_incompatible", "mode_incompatible", "edge_endpoint_missing", "branch_handle_invalid", "branch_unconnected", "output_name_duplicate", "output_name_duplicate"}) {
		t.Fatal(issues)
	}
	if !reflect.DeepEqual(issues[2].Loc, []any{"edges", "gone", "target"}) || issues[2].NodeID != nil || issues[3].Message != "sourceHandle 'bad' is not a branch of 'b'; use one of ['false', 'true']" || issues[4].Severity != "warning" ||
		!reflect.DeepEqual(issues[6].Loc, []any{"nodes", "z", "data", "outputs", 0, "variable"}) {
		t.Fatal(issues)
	}
	if rows := checkIssues(t, "workflow", `{"nodes":[{"id":"n","data":{"type":"iteration","start_node_id":"x","iterator_selector":["sys","files"],"output_selector":["sys","files"]}}]}`); len(rows) != 1 || rows[0].Code != "container_start_missing" {
		t.Fatal(rows)
	}
}

func TestNodeFieldChecks(t *testing.T) {
	for typ, versions := range nodeSchemas {
		for version := range versions {
			key := NodeType{Type: typ, Version: version}
			if nodeValidators[key]().schema == nil {
				t.Fatal(key)
			}
		}
	}
	issues := checkIssues(t, "workflow", `{"nodes":[
 {"id":"l","data":{"type":"llm","prompt_template":[],"context":{}}},
 {"id":"s","data":{"type":"start","variables":[{"label":"field"}]}},
 {"id":"w","data":{"type":"not-registered"}},
 {"id":"k","data":{"type":"code","code_language":"python3","code":1,"outputs":[]}}
 ]}`)
	want := [][]any{{"nodes", "l", "data", "model"}, {"nodes", "l", "data", "context", "enabled"}, {"nodes", "s", "data", "variables", 0, "variable"}, {"nodes", "s", "data", "variables", 0, "type"}, {"nodes", "w", "data", "type"}, {"nodes", "k", "data", "code"}, {"nodes", "k", "data", "outputs"}}
	if len(issues) != len(want) {
		t.Fatal(issues)
	}
	for i, loc := range want {
		if !reflect.DeepEqual(issues[i].Loc, loc) {
			t.Fatal(i, issues[i])
		}
	}
	if issues[0].Message != "Field required" || issues[4].Code != "unknown_node_type" || issues[5].Message != "Input should be a valid string" {
		t.Fatal(issues)
	}
}

func TestLegacyNodeInputsRemainIntact(t *testing.T) {
	var graph map[string]any
	if err := json.Unmarshal([]byte(`{"nodes":[
 {"id":"a","data":{"type":"http-request","method":"GET","url":"https://example.org","params":"","headers":"","authorization":{"type":"no-auth"},"body":{"type":"none","data":""}}},
 {"id":"b","data":{"type":"tool","provider_type":"builtin","provider_id":"p","provider_name":"p","tool_name":"n","tool_label":"n","tool_parameters":{"field":"{{#a.body#}}"}}},
 {"id":"c","data":{"type":"knowledge-retrieval-v2","control_space_ids":["019f0000-0000-7000-8000-000000000001"],"metadata_filters":{"node_kinds":["section"]},"query_variable_selector":["sys","query"]}},
 {"id":"d","data":{"type":"agent","version":"2"}},
 {"id":"e","data":{"type":"assigner","version":"2","items":[]}}
 ]}`), &graph); err != nil {
		t.Fatal(err)
	}
	before, _ := json.Marshal(graph)
	if issues := CheckGraph(graph, "workflow"); len(issues) != 0 {
		t.Fatal(issues)
	}
	after, _ := json.Marshal(graph)
	if string(before) != string(after) {
		t.Fatal("validation modified draft")
	}
}
