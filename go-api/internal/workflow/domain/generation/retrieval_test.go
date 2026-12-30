package generation

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestGeneratedKnowledgeContext(t *testing.T) {
	const source = `{"nodes":[
 {"id":"aa","data":{"type":"start"}},
 {"id":"a-a","data":{"type":"knowledge-retrieval"}},
 {"id":"知识","data":{"type":"knowledge-retrieval"}},
 {"id":"retrieval_context","data":{"type":"code"}},
 {"id":"ask-me","data":{"type":"llm","context":{"enabled":true,"variable_selector":["知识","result"]},"prompt_template":[{"role":"user","text":"use {{#a-a.result#}}"},{"role":"assistant","text":"ok"}]}}
 ],"edges":[{"source":"知识","target":"ask-me"},{"source":"a-a","target":"ask-me"},{"source":"知识","target":"ask-me"},{"source":"aa","target":"ask-me"}]}`
	var g Graph
	if err := json.Unmarshal([]byte(source), &g); err != nil {
		t.Fatal(err)
	}
	g.sanitizeIDs()
	g.combineRetrievals()
	if len(g.Nodes) != 6 || len(g.Edges) != 4 || g.Nodes[1]["id"] != "aa_2" || g.Nodes[2]["id"] != "node_1" || g.Nodes[5]["id"] != "retrieval_context_2" {
		t.Fatal(g)
	}
	model := obj(g.Nodes[4]["data"])
	selector := obj(model["context"])["variable_selector"].([]any)
	if !slices.Equal(selector, []any{"retrieval_context_2", "output"}) || objects(model["prompt_template"])[0]["text"] != "use {{#aa_2.result#}}\n\n{{#context#}}" {
		t.Fatal(model)
	}
	combine := obj(g.Nodes[5]["data"])
	if strings.Count(text(combine["template"]), "{{ item.content }}") != 2 || g.Edges[1]["source"] != "node_1" || g.Edges[3]["target"] != "askme" {
		t.Fatal(combine, g.Edges)
	}
	g.combineRetrievals()
	ensureContext(model)
	if len(g.Nodes) != 6 || strings.Count(text(objects(model["prompt_template"])[0]["text"]), "{{#context#}}") != 1 {
		t.Fatal("duplicate context")
	}
}

func TestContainerRename(t *testing.T) {
	g := Graph{Nodes: []Object{
		{"id": "a-b", "data": Object{"type": "loop", "start_node_id": "a-bstart"}},
		{"id": "a-bstart", "parentId": "a-b", "data": Object{"loop_id": "a-b"}},
		{"id": "abstart"},
	}}
	g.sanitizeIDs()
	if g.Nodes[0]["id"] != "ab" || g.Nodes[1]["parentId"] != "ab" || obj(g.Nodes[0]["data"])["start_node_id"] != "abstart_2" {
		t.Fatal(g.Nodes)
	}
}
