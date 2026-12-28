package engine

import (
	"maps"
	"regexp"
	"slices"
	"strings"
)

type Selector []string

type Segment struct {
	Text     string
	Selector Selector
	Variable string
}

var placeholder = regexp.MustCompile(`\{\{#([a-zA-Z0-9_-]{1,50}(?:\.[a-zA-Z_][a-zA-Z0-9_]{0,29}){1,10})#\}\}`)

// ParseTemplate keeps repeated selectors and literal text in output order.
func ParseTemplate(text string) []Segment {
	var parts []Segment
	pos := 0
	for _, m := range placeholder.FindAllStringSubmatchIndex(text, -1) {
		if pos < m[0] {
			parts = append(parts, Segment{Text: text[pos:m[0]]})
		}
		parts = append(parts, Segment{Selector: strings.Split(text[m[2]:m[3]], ".")})
		pos = m[1]
	}
	if pos < len(text) {
		parts = append(parts, Segment{Text: text[pos:]})
	}
	return parts
}

func selector(v any) Selector {
	items, _ := v.([]any)
	if len(items) < 2 {
		return nil
	}
	path := make(Selector, len(items))
	for i, it := range items {
		s, ok := it.(string)
		if !ok {
			return nil
		}
		path[i] = s
	}
	return path
}

func (n *Node) readSelectors(data map[string]any) {
	// End outputs and Answer templates also define the stream order.
	switch n.Type {
	case "answer":
		answer, _ := data["answer"].(string)
		n.template = ParseTemplate(answer)
	case "end":
		outputs, _ := data["outputs"].([]any)
		for i, o := range outputs {
			output, _ := o.(map[string]any)
			if i > 0 {
				n.template = append(n.template, Segment{Text: "\n"})
			}
			if s := selector(output["value_selector"]); len(s) > 0 {
				variable, _ := output["variable"].(string)
				n.template = append(n.template, Segment{Variable: variable, Selector: s})
			}
		}
		if k := len(n.template); k > 0 && n.template[k-1].Text == "\n" {
			n.template = n.template[:k-1]
		}
	case "assigner":
		if s := selector(data["assigned_variable_selector"]); len(s) == 2 {
			n.writes = append(n.writes, [2]string(s))
		}
		items, _ := data["items"].([]any)
		for _, item := range items {
			m, _ := item.(map[string]any)
			if s := selector(m["variable_selector"]); len(s) == 2 {
				n.writes = append(n.writes, [2]string(s))
			}
		}
	}
	if n.Type == "answer" || n.Type == "end" {
		for _, part := range n.template {
			if len(part.Selector) > 0 {
				n.selectors = append(n.selectors, part.Selector)
			}
		}
		return
	}
	n.scan("", data)
}

func (n *Node) scan(key string, value any) {
	switch v := value.(type) {
	case map[string]any:
		for _, k := range slices.Sorted(maps.Keys(v)) {
			if k == "title" || k == "desc" {
				continue
			}
			if k == "value" && (v["input_type"] == "variable" || v["type"] == "variable" || v["value_type"] == "variable") {
				n.scan("value_selector", v[k])
			} else {
				n.scan(k, v[k])
			}
		}
	case []any:
		if strings.HasSuffix(key, "_selector") || key == "selector" || key == "variables" {
			if s := selector(v); s != nil {
				n.selectors = append(n.selectors, s)
				return
			}
		}
		for _, item := range v {
			n.scan(key, item)
		}
	case string:
		for _, m := range placeholder.FindAllStringSubmatch(v, -1) {
			n.selectors = append(n.selectors, strings.Split(m[1], "."))
		}
	}
}

func (p *Plan) add(n Node) {
	p.order = append(p.order, n.ID)
	p.nodes[n.ID] = n
	if n.Execution == Response {
		p.responses = append(p.responses, n.ID)
		refs := make(map[[2]string]bool)
		for _, s := range n.selectors {
			if len(s) >= 2 {
				refs[[2]string(s[:2])] = true
			}
		}
		p.dependencies[n.ID] = refs
	}
}
