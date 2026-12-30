package generation

import (
	"maps"
	"slices"
	"strings"
)

// A native API response schema is documentation for the returned body.
// Only actual runtime bindings can reference the text, json or files
// channels. A pair appearing in a schema example is not a selector.
type apiReferences struct {
	ids  map[string]bool
	refs map[reference]bool
}

func (g Graph) runtimeReferences() []reference {
	refs := references(g.Nodes, "")
	a := apiReferences{ids: map[string]bool{}, refs: map[reference]bool{}}
	for _, n := range g.Nodes {
		if nativeAPI(obj(n["data"])) {
			a.ids[text(n["id"])] = true
		}
	}
	if len(a.ids) == 0 {
		return refs
	}
	for _, r := range refs {
		if !a.ids[r[0]] {
			a.refs[r] = true
		}
	}
	for _, n := range g.Nodes {
		d := obj(n["data"])
		a.runtime(d)
		a.walk(d)
	}
	return slices.SortedFunc(maps.Keys(a.refs), func(x, y reference) int { return slices.Compare(x[:], y[:]) })
}

func (a apiReferences) selector(raw any) {
	values, _ := raw.([]any)
	if len(values) < 2 {
		return
	}
	parts := make([]string, len(values))
	for i, value := range values {
		parts[i] = strings.TrimSpace(text(value))
		if parts[i] == "" {
			return
		}
	}
	if a.ids[parts[0]] {
		a.refs[reference{parts[0], strings.Join(parts[1:], ".")}] = true
	}
}

func (a apiReferences) placeholders(v any) {
	for _, m := range variableRef.FindAllStringSubmatch(text(v), -1) {
		if a.ids[m[1]] {
			a.refs[reference{m[1], m[2]}] = true
		}
	}
}

func (a apiReferences) walk(value any) {
	switch v := value.(type) {
	case string:
		a.placeholders(v)
	case []Object:
		for _, o := range v {
			a.walk(o)
		}
	case []any:
		for _, o := range v {
			a.walk(o)
		}
	case Object:
		kind := text(v["type"])
		if kind == "constant" {
			return
		}
		a.selector(v["value_selector"])
		a.selector(v["variable_selector"])
		if kind == "variable" {
			a.selector(v["value"])
		}
		for key, item := range v {
			if !selectorAllowed(key) {
				continue
			}
			switch key {
			case "value":
				if v["input_type"] != "constant" && v["value_type"] != "constant" {
					a.placeholders(item)
				}
				continue
			case "output_schema", "input_schema", "parameter_schema", "paramSchemas", "schema", "metadata", "tool_configurations", "example", "examples":
				continue
			case "code":
				if kind == "code" {
					continue
				}
			case "context":
				if kind == "llm" && !truthy(obj(item)["enabled"]) {
					continue
				}
			case "vision":
				if (kind == "llm" || kind == "question-classifier" || kind == "parameter-extractor") && !truthy(obj(item)["enabled"]) {
					continue
				}
			case "body":
				if kind == "http-request" {
					continue
				}
			case "filter_by":
				if kind == "list-operator" && !truthy(obj(item)["enabled"]) {
					continue
				}
			case "outputs":
				if obj(item) != nil {
					continue
				}
			case "variables":
				if kind == "start" || kind == "variable-aggregator" || kind == "variable-assigner" {
					continue
				}
			case "advanced_settings":
				if kind == "variable-aggregator" || kind == "variable-assigner" {
					continue
				}
			case "inputs":
				if kind == "human-input" {
					continue
				}
			}
			a.walk(item)
		}
	}
}

var selectorFields = map[string][]string{
	"iteration":           {"iterator_selector", "output_selector"},
	"knowledge-retrieval": {"query_variable_selector", "query_attachment_selector"},
	"question-classifier": {"query_variable_selector"},
	"list-operator":       {"variable"},
	"parameter-extractor": {"query"},
	"assigner":            {"assigned_variable_selector", "input_variable_selector"},
}

func (a apiReferences) runtime(d Object) {
	kind := text(d["type"])
	for _, name := range selectorFields[kind] {
		a.selector(d[name])
	}
	switch kind {
	case "variable-aggregator", "variable-assigner":
		groups := []Object{d}
		if settings := obj(d["advanced_settings"]); truthy(settings["group_enabled"]) {
			groups = objects(settings["groups"])
		}
		for _, group := range groups {
			variables, _ := group["variables"].([]any)
			for _, v := range variables {
				a.selector(v)
			}
		}
	case "human-input":
		for _, item := range objects(d["inputs"]) {
			var source Object
			switch item["type"] {
			case "paragraph":
				source = obj(item["default"])
			case "select":
				source = obj(item["option_source"])
			}
			if source["type"] == "variable" {
				a.selector(source["selector"])
			}
		}
	case "assigner":
		for _, item := range objects(d["items"]) {
			if item["input_type"] == "variable" {
				a.selector(item["value"])
			}
		}
	case "loop":
		for _, item := range objects(d["loop_variables"]) {
			if item["value_type"] == "variable" {
				a.selector(item["value"])
			}
		}
	case "http-request":
		body := obj(d["body"])
		items := objects(body["data"])
		switch typ := text(body["type"]); typ {
		case "binary":
			if len(items) == 1 {
				a.selector(items[0]["file"])
			}
		case "json", "raw-text", "x-www-form-urlencoded", "form-data":
			for i, item := range items {
				if i > 0 && (typ == "json" || typ == "raw-text") {
					break
				}
				a.placeholders(item["key"])
				if typ == "form-data" && item["type"] != "text" {
					a.selector(item["file"])
				} else {
					a.placeholders(item["value"])
				}
			}
		}
	case "tool", "agent":
		for _, raw := range obj(d[kind+"_parameters"]) {
			binding := obj(raw)
			if binding["type"] == "mixed" || binding["type"] == "constant" {
				a.placeholders(binding["value"])
			}
		}
	}
}
