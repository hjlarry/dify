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
