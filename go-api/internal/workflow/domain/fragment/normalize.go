package fragment

import "strings"

var primaryOutputs = map[string]string{
	"template-transform": "output", "variable-aggregator": "output", "iteration": "output",
	"knowledge-retrieval": "result", "question-classifier": "class_name", "http-request": "body",
}

func (s *editState) normalizeSelector(path []string) []string {
	path[0] = s.resolve(path[0])
	n := s.nodes[path[0]]
	if n == nil {
		return path
	}
	if n.Kind() == "llm" && structured(n.Data) {
		switch path[1] {
		case "text", "structured_output", "reasoning_content", "usage", "finish_reason", "files":
		default:
			if _, ok := schemaProperties(structuredSchema(n.Data))[path[1]]; ok {
				return append([]string{path[0], "structured_output"}, path[1:]...)
			}
		}
	}
	if primary := primaryOutputs[n.Kind()]; primary != "" && len(path) == 2 && path[1] == "text" {
		if _, ok := outputs(*n).types[primary]; ok {
			path[1] = primary
		}
	}
	return path
}

func normalizeLLM(data Object) {
	on, enabled := data["structured_output_switch_on"], data["structured_output_enabled"]
	off := on == false || enabled == false
	if on == true || len(schemaProperties(structuredSchema(data))) > 0 && !off {
		data["structured_output_enabled"] = true
		data["structured_output_switch_on"] = true
	} else if off {
		data["structured_output_enabled"] = false
		data["structured_output_switch_on"] = false
	}
}

func (s *editState) normalize() {
	seen := map[Link]bool{}
	unique := s.links[:0]
	for _, l := range s.links {
		l.Source = s.resolve(l.Source)
		l.Target = s.resolve(l.Target)
		if !seen[l] {
			unique = append(unique, l)
			seen[l] = true
		}
	}
	s.links = unique
	var changed []*Node
	for _, id := range s.order {
		if !s.created[id] && !s.edited[id] {
			continue
		}
		n := s.nodes[id]
		if n.Kind() == "llm" {
			normalizeLLM(n.Data)
		}
		changed = append(changed, n)
	}
	for _, n := range changed {
		n.Data = obj(n.order.selectors(n.Data, "", s.normalizeSelector))
	}
	for _, n := range changed {
		if n.Kind() != "iteration" {
			continue
		}
		for _, key := range []string{"iterator_selector", "output_selector"} {
			path := pathParts(n.Data[key])
			if len(path) < 2 || s.nodes[path[0]] == nil {
				continue
			}
			typ := selectorType(*s.nodes[path[0]], path)
			if typ == "" {
				continue
			}
			if key == "iterator_selector" {
				if typ != "any" {
					n.Data["iterator_input_type"] = typ
				}
			} else {
				if !strings.HasPrefix(typ, "array") {
					typ = "array[" + typ + "]"
				}
				n.Data["output_type"] = typ
			}
		}
	}
}
