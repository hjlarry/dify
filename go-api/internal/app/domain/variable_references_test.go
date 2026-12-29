package domain

import (
	"fmt"
	"strings"
	"testing"
)

func TestVariableWarning(t *testing.T) {
	for _, tc := range []struct {
		name, router, edges string
		warn                bool
	}{
		{"opposite", `{"type":"if-else"}`, "r/p/true r/c/false p/c", true},
		{"siblings", `{"type":"if-else"}`, "r/p/true r/c/true", false},
		{"unwired", `{"type":"if-else","cases":[{"case_id":"A"}]}`, "r/p/A s/c", true},
		{"always", `{"type":"if-else"}`, "r/p/true r/p/false s/c", false},
		{"parallel", `{"type":"code"}`, "r/p r/c", false},
		{"on error", `{"type":"code","error_strategy":"fail-branch"}`, "r/p r/c/fail-branch", true},
		{"timeout", `{"type":"human-input","user_actions":[{"id":"go","title":"Go"}]}`, "r/p/go s/c", true},
		{"classifier", `{"type":"question-classifier","classes":[{"id":"one"},{"id":"two"}]}`, "r/p/one r/c/two", true},
		{"routes", `{"type":"agent","agent_output_routes":{"enabled":true,"routes":[{"id":"one"},{"id":"two"}]}}`, "r/p/one r/c/two", true},
		{"disconnected", `{"type":"if-else"}`, "r/p/true", false},
		{"cycle", `{"type":"code"}`, "r/p p/r r/c", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var edges []string
			for _, edge := range strings.Fields("s/r " + tc.edges) {
				parts := strings.Split(edge+"/source", "/")
				edges = append(edges, fmt.Sprintf(`{"source":%q,"target":%q,"sourceHandle":%q}`, parts[0], parts[1], parts[2]))
			}
			raw := fmt.Sprintf(`{"nodes":[{"id":"s","data":{"type":"start"}},{"id":"r","data":%s},
				{"id":"p","data":{"type":"code","title":"Producer"}},
				{"id":"c","data":{"type":"llm","title":"Reader","query_selector":["p","text"],"prompt":"{{#p.result#}}",
				"args":[{"type":"variable","value":["p","again"]}]}}],"edges":[%s]}`, tc.router, strings.Join(edges, ","))
			g, err := InspectGraph([]byte(raw), true)
			if err != nil {
				t.Fatal(err)
			}
			warn := g.VariableWarning()
			if (warn != nil) != tc.warn || warn != nil && *warn != `1 variable reference may read a skipped branch output. Use a Variable Aggregator or a default value — "Reader" ← "Producer".` {
				t.Fatalf("wrong advisory for %s", raw)
			}
		})
	}
}

func TestVariableReferenceSources(t *testing.T) {
	for _, input := range []struct {
		typ, fields string
		want        bool
	}{
		{"code", `"params":[{"type":"variable","value":["p-1","text"]}]`, true},
		{"code", `"prompt":"{{#p-1.text#}} {{#p-1.x#}}"`, true},
		{"code", `"answer":"#p-1.text# {{#env.name#}} {{#c.foo#}} {{#nested.x#}}"`, false},
		{"code", `"selector":["p-1","x"]`, true},
		{"variable-aggregator", `"input_selector":["p-1","x"]`, false},
		{"variable-assigner", `"input_selector":["p-1","x"]`, false},
	} {
		raw := fmt.Sprintf(`{"nodes":[{"id":"s","data":{"type":"start"}},{"id":"p-1","data":{"type":"code"}},
			{"id":"nested","parentId":"loop","data":{"type":"code","selector":["p-1","x"]}},
			{"id":"c","data":{"type":%q,%s}}],"edges":[{"source":"s","target":"c"},{"source":"s","target":"nested"}]}`, input.typ, input.fields)
		g, err := InspectGraph([]byte(raw), false)
		if err != nil || (g.VariableWarning() != nil) != input.want {
			t.Fatalf("%s %v", input.fields, err)
		}
	}
}
