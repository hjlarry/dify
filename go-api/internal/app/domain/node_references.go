package domain

import (
	"maps"
	"slices"
	"strings"

	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

// Graphon asks each authoring node for its own input mapping. This is
// different from a runtime walk: child nodes are checked separately and
// output declarations are not themselves input mappings.
func (g Graph) referenceIssues(id string) []GraphIssue {
	data := g.nodes[id]
	var order []string
	refs := map[string]string{}
	record := func(key string, selector []string) {
		if len(selector) == 0 {
			return
		}
		if key == "" {
			key = "#" + strings.Join(selector, ".") + "#"
		}
		if _, ok := refs[key]; !ok {
			order = append(order, key)
		}
		refs[key] = selector[0]
	}
	from := func(key string, raw any) {
		values, _ := raw.([]any)
		path := make([]string, len(values))
		for i, part := range values {
			path[i] = text(part)
		}
		record(key, path)
	}
	template := func(raw any) {
		for _, part := range engine.ParseTemplate(text(raw)) {
			record("", part.Selector)
		}
	}
	each := func(raw any, visit func(map[string]any)) {
		items, _ := raw.([]any)
		for _, item := range items {
			visit(obj(item))
		}
	}
	variable := func(v map[string]any) { from(text(v["variable"]), v["value_selector"]) }
	switch data["type"] {
	case "answer":
		template(data["answer"])
	case "code", "template-transform":
		each(data["variables"], variable)
	case "iteration":
		from("input_selector", data["iterator_selector"])
	case "loop":
		each(data["loop_variables"], func(v map[string]any) {
			if v["value_type"] == "variable" {
				from(text(v["label"]), v["value"])
			}
		})
	case "document-extractor":
		from("files", data["variable_selector"])
	case "knowledge-retrieval", "knowledge-retrieval-v2":
		from("query", data["query_variable_selector"])
		from("queryAttachment", data["query_attachment_selector"])
	case "parameter-extractor":
		from("query", data["query"])
		template(data["instruction"])
	case "question-classifier":
		from("query", data["query_variable_selector"])
		template(data["instruction"])
	case "if-else":
		each(data["cases"], func(c map[string]any) {
			each(c["conditions"], func(v map[string]any) { from("", v["variable_selector"]) })
		})
	case "assigner":
		if authoringType(data).Version == "1" {
			from("", data["assigned_variable_selector"])
			from("", data["input_variable_selector"])
		} else {
			each(data["items"], func(v map[string]any) {
				from("", v["variable_selector"])
				if v["input_type"] == "variable" {
					from("", v["value"])
				}
			})
		}
	case "http-request":
		template(data["url"])
		template(data["headers"])
		template(data["params"])
		body := obj(data["body"])
		each(body["data"], func(row map[string]any) {
			switch body["type"] {
			case "none":
				return
			case "binary":
				from("", row["file"])
				return
			}
			template(row["key"])
			if body["type"] == "form-data" && row["type"] == "file" {
				from("", row["file"])
			} else {
				template(row["value"])
			}
		})
	case "llm":
		jinja := false
		prompt := func(v map[string]any) {
			if v["edition_type"] == "jinja2" {
				jinja = true
			} else {
				template(v["text"])
			}
		}
		if p := obj(data["prompt_template"]); p != nil {
			prompt(p)
		} else {
			each(data["prompt_template"], prompt)
		}
		template(obj(data["memory"])["query_prompt_template"])
		if c := obj(data["context"]); c["enabled"] == true {
			from("#context#", c["variable_selector"])
		}
		if v := obj(data["vision"]); v["enabled"] == true {
			from("#files#", obj(v["configs"])["variable_selector"])
		}
		if jinja {
			each(obj(data["prompt_config"])["jinja2_variables"], variable)
		}
	case "agent", "tool":
		agent := data["type"] == "agent"
		if agent && authoringType(data).Version == "2" {
			template(data["agent_task"])
			if routes := obj(data["agent_output_routes"]); routes["enabled"] == true {
				each(routes["routes"], func(r map[string]any) { template(r["name"]) })
			}
			break
		}
		params := obj(data["tool_parameters"])
		if agent {
			params = obj(data["agent_parameters"])
		}
		for _, key := range slices.Sorted(maps.Keys(params)) {
			input := obj(params[key])
			if input["type"] == "variable" {
				if !agent {
					key = ""
				}
				from(key, input["value"])
			} else if input["type"] == "mixed" || agent && input["type"] == "constant" {
				template(input["value"])
			}
		}
	}
	var issues []GraphIssue
	for _, key := range order {
		head := refs[key]
		if head == "sys" || head == "env" || head == "conversation" || g.nodes[head] != nil {
			continue
		}
		msg := id + "." + key + " reads node " + graphLiteral(head) + ", which is not in the graph"
		issues = append(issues, graphIssue("reference_missing", id, msg, dataLoc(id)...))
	}
	return issues
}
