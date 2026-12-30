package generation

import (
	"fmt"
	"slices"
	"strings"
)

func ensureContext(data Object) {
	const placeholder = "{{#context#}}"
	if prompt := obj(data["prompt_template"]); prompt != nil {
		if value := text(prompt["text"]); !strings.Contains(value, placeholder) {
			prompt["text"] = value + "\n\n" + placeholder
		}
		return
	}
	var last Object
	for _, m := range objects(data["prompt_template"]) {
		if strings.Contains(text(m["text"]), placeholder) {
			return
		}
		if m["role"] == "user" {
			last = m
		}
	}
	if last != nil {
		last["text"] = text(last["text"]) + "\n\n" + placeholder
		return
	}
	extra := Object{"role": "user", "text": placeholder}
	switch messages := data["prompt_template"].(type) {
	case []Object:
		data["prompt_template"] = append(messages, extra)
	case []any:
		data["prompt_template"] = append(messages, extra)
	}
}

// A model context selector binds one value. Combine multiple incoming
// retrieval results only when one of them was selected as model context.
func (g *Graph) combineRetrievals() {
	used, retrieval := map[string]bool{}, map[string]bool{}
	for _, n := range g.Nodes {
		id := text(n["id"])
		used[id] = true
		retrieval[id] = obj(n["data"])["type"] == "knowledge-retrieval"
	}
	for _, n := range g.Nodes {
		data := obj(n["data"])
		ctx := obj(data["context"])
		sel, _ := ctx["variable_selector"].([]any)
		if data["type"] != "llm" || ctx["enabled"] != true || len(sel) != 2 || sel[1] != "result" {
			continue
		}
		id := text(n["id"])
		var sources []string
		incoming := func(e Object) bool { return e["target"] == id && retrieval[text(e["source"])] }
		for _, e := range g.Edges {
			if source := text(e["source"]); incoming(e) && !slices.Contains(sources, source) {
				sources = append(sources, source)
			}
		}
		if len(sources) < 2 || !slices.Contains(sources, text(sel[0])) {
			continue
		}
		template := uniqueID("retrieval_context", used)
		g.Edges = slices.DeleteFunc(g.Edges, incoming)
		var fields []any
		var sections []string
		for i, source := range sources {
			name := fmt.Sprintf("knowledge_%d", i+1)
			fields = append(fields, Object{"variable": name, "value_selector": []any{source, "result"}})
			sections = append(sections, fmt.Sprintf("## Knowledge source %d\n{%% for item in %s %%}{{ item.content }}\n{%% endfor %%}", i+1, name))
			g.Edges = append(g.Edges, Object{"source": source, "target": template, "type": "custom"})
		}
		g.Nodes = append(g.Nodes, Object{"id": template, "type": "custom", "position": Object{"x": 0, "y": 0}, "data": Object{
			"type": "template-transform", "title": "Combine Knowledge", "variables": fields, "template": strings.Join(sections, "\n\n"),
		}})
		g.Edges = append(g.Edges, Object{"source": template, "target": id, "type": "custom"})
		ctx["variable_selector"] = []any{template, "output"}
		ensureContext(data)
	}
}
