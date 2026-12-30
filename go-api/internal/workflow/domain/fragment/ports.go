package fragment

import (
	"cmp"
	"slices"
)

// The order is part of the canvas tool reply, including when an explicit
// output overrides one already declared by a node or by its error policy.
type ports struct {
	names []string
	types map[string]string
}

func (p *ports) add(name, typ string) {
	if _, seen := p.types[name]; !seen {
		p.names = append(p.names, name)
	}
	p.types[name] = typ
}

func schemaProperties(schema any) Object { return obj(obj(schema)["properties"]) }
func schemaType(schema any) string {
	d := obj(schema)
	typ := text(d["type"])
	for _, v := range list(d["type"]) {
		if v != "null" {
			typ = text(v)
			break
		}
	}
	switch typ {
	case "array":
		return "array[" + cmp.Or(schemaType(d["items"]), "any") + "]"
	case "integer":
		return "number"
	case "string", "number", "boolean", "object", "file":
		return typ
	}
	return ""
}

func structured(d Object) bool {
	return d["structured_output_enabled"] == true || d["structured_output_switch_on"] == true
}
func structuredSchema(d Object) Object { return obj(obj(d["structured_output"])["schema"]) }
func selectorType(n Node, path []string) string {
	if len(path) < 2 {
		return ""
	}
	if len(path) == 2 {
		return outputs(n).types[path[1]]
	}
	var schema any
	switch {
	case n.Kind() == "llm" && path[1] == "structured_output":
		schema = structuredSchema(n.Data)
	case n.Kind() == "tool":
		schema = schemaProperties(n.Data["output_schema"])[path[1]]
	default:
		return ""
	}
	for _, name := range path[2:] {
		schema = schemaProperties(schema)[name]
	}
	return schemaType(schema)
}

var startOutputTypes = map[string]string{"number": "number", "checkbox": "boolean", "json_object": "object", "file": "file", "file-list": "array[file]"}

func outputs(n Node) ports {
	d := n.Data
	p := ports{names: []string{}, types: map[string]string{}}
	if strategy := text(d["error_strategy"]); strategy == "fail-branch" || strategy == "default-value" {
		p.add("error_message", "string")
		p.add("error_type", "string")
	}
	switch n.Kind() {
	case "start":
		for _, raw := range list(d["variables"]) {
			v := obj(raw)
			if name := text(v["variable"]); name != "" {
				p.add(name, cmp.Or(startOutputTypes[text(v["type"])], "string"))
			}
		}
	case "code":
		declared := obj(d["outputs"])
		for _, name := range n.order.fields["outputs"].keys(declared) {
			if v := obj(declared[name]); v != nil {
				p.add(name, text(v["type"]))
			}
		}
	case "llm":
		p.add("text", "string")
		p.add("reasoning_content", "string")
		p.add("usage", "object")
		if structured(d) {
			p.add("structured_output", "object")
		}
	case "tool":
		for _, name := range n.Outputs {
			p.add(name, "")
		}
		p.add("text", "string")
		p.add("json", "array[object]")
		p.add("files", "array[file]")
		properties := schemaProperties(d["output_schema"])
		for _, name := range n.order.fields["output_schema"].fields["properties"].keys(properties) {
			p.add(name, schemaType(properties[name]))
		}
	case "loop":
		for _, v := range list(d["loop_variables"]) {
			if name := text(obj(v)["label"]); name != "" {
				p.add(name, text(obj(v)["var_type"]))
			}
		}
	case "iteration":
		p.add("output", cmp.Or(text(d["output_type"]), "array[string]"))
	case "template-transform":
		p.add("output", "string")
	case "knowledge-retrieval":
		p.add("result", "array[object]")
	case "variable-aggregator":
		adv := obj(d["advanced_settings"])
		if groups := list(adv["groups"]); adv["group_enabled"] == true && groups != nil {
			for _, item := range groups {
				g := obj(item)
				if name := text(g["group_name"]); name != "" {
					p.add(name, cmp.Or(text(g["output_type"]), "any"))
				}
			}
		} else {
			p.add("output", cmp.Or(text(d["output_type"]), "any"))
		}
	case "question-classifier":
		p.add("class_name", "string")
		p.add("usage", "object")
	case "parameter-extractor":
		for _, raw := range list(d["parameters"]) {
			v := obj(raw)
			if name := text(v["name"]); name != "" {
				p.add(name, cmp.Or(text(v["type"]), "string"))
			}
		}
		p.add("__is_success", "number")
		p.add("__reason", "string")
	case "http-request":
		p.add("body", "string")
		p.add("status_code", "number")
		p.add("headers", "object")
		p.add("files", "array[file]")
	case "document-extractor":
		p.add("text", "string")
	case "list-operator":
		p.add("result", "array[any]")
		p.add("first_record", "any")
		p.add("last_record", "any")
	case "human-input":
		for _, raw := range list(d["inputs"]) {
			if name := text(obj(raw)["output_variable_name"]); name != "" {
				p.add(name, "string")
			}
		}
		p.add("__action_id", "string")
		p.add("__rendered_content", "string")
	default:
		for _, name := range n.Outputs {
			p.add(name, "")
		}
	}
	return p
}

func handles(n Node) []string {
	out := []string{}
	switch n.Kind() {
	case "if-else":
		for _, v := range list(n.Data["cases"]) {
			out = append(out, text(obj(v)["case_id"]))
		}
		out = append(out, "false")
	case "question-classifier":
		for _, v := range list(n.Data["classes"]) {
			out = append(out, text(obj(v)["id"]))
		}
	case "human-input":
		for _, v := range list(n.Data["user_actions"]) {
			if obj(v) != nil {
				out = append(out, text(obj(v)["id"]))
			}
		}
		if len(out) > 0 {
			out = append(out, "__timeout")
		} else {
			out = append(out, n.Handles...)
		}
	default:
		out = append(out, n.Handles...)
	}
	if n.Data["error_strategy"] == "fail-branch" && !slices.Contains(out, "fail-branch") {
		out = append(out, "fail-branch")
	}
	return out
}
