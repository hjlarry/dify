package generation

import (
	"slices"
	"strings"
	"sync"
	"testing"
)

func TestGraphDiagnostics(t *testing.T) {
	g := Graph{Nodes: []Object{
		{"id": "s", "data": Object{"type": "start"}},
		{"id": "h", "data": Object{"type": "http-request", "body": Object{"type": "json", "data": []any{}}}},
		{"id": "b", "data": Object{"type": "if-else", "conditions": []Object{{"variable_selector": []any{"h", "status_code"}, "comparison_operator": "is"}}}},
		{"id": "p", "data": Object{"type": "loop", "start_node_id": "missing"}},
		{"id": "t", "parentId": "s", "data": Object{"type": "tool", "provider_id": "x", "tool_name": "find"}},
		{"id": "t", "data": Object{"type": "code", "body": "{{#h.result#}} {{#sys.query#}}"}},
	}, Edges: []Object{
		{"source": "h", "target": "b"}, {"source": "b", "target": "h", "sourceHandle": "bad"},
		{"source": "s", "target": "s"}, {"source": "x", "target": "p"},
	}}
	issues := g.Issues("advanced-chat", []Tool{})
	var codes []string
	for _, e := range issues {
		codes = append(codes, e.Code)
	}
	want := []string{"DUPLICATE_NODE_ID", "MISSING_TERMINAL", "DANGLING_EDGE", "GRAPH_CYCLE", "GRAPH_CYCLE", "UNKNOWN_NODE_REFERENCE", "INVALID_CONTAINER", "INVALID_CONTAINER", "UNKNOWN_TOOL", "INVALID_BRANCH_HANDLE", "INVALID_HTTP_BODY", "UNRESOLVED_REFERENCE", "INVALID_SCHEMA"}
	if !slices.Equal(codes, want) {
		t.Fatal(issues)
	}
	if *issues[3].NodeID != "s" || issues[4].NodeID != nil || !strings.Contains(issues[4].Detail, "b, h") || *issues[11].NodeID != "h" || !strings.HasPrefix(issues[12].Detail, "conditions.0.comparison_operator") {
		t.Fatal(issues)
	}
}

func TestNativeAPIReferences(t *testing.T) {
	api := Object{"type": "tool", "provider_id": "00000000-1111-2222-3333-aaaabbbbcccc", "provider_type": "api", "tool_name": "query"}
	g := Graph{Nodes: []Object{
		{"id": "s", "data": Object{"type": "start"}},
		{"id": "api", "data": api},
		{"id": "code", "data": Object{"type": "code", "code": "{{#api.ignored#}}", "metadata": Object{"value_selector": []any{"api", "metadata"}}}},
		{"id": "model", "data": Object{"type": "llm", "context": Object{"enabled": false, "variable_selector": []any{"api", "disabled"}}}},
		{"id": "e", "data": Object{"type": "end", "outputs": []Object{{"value_selector": []any{"api", "json", "name"}}, {"value_selector": []any{"api", "text"}}}}},
	}}
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			issues := g.Issues("workflow", []Tool{{Provider: text(api["provider_id"]), Kind: "api", Name: "query"}})
			if len(issues) != 1 || issues[0].Code != "UNRESOLVED_REFERENCE" || !strings.Contains(issues[0].Detail, "{#api.json.name#}") || !strings.Contains(issues[0].Detail, "whole json or text envelope") {
				t.Error(issues)
			}
		})
	}
	wg.Wait()
}
