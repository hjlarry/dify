package generation

import (
	"cmp"
	"regexp"
	"strings"

	"github.com/google/uuid"
)

var variableRef = regexp.MustCompile(`\{\{#([a-zA-Z0-9_]{1,50})\.([a-zA-Z_][a-zA-Z0-9_]{0,29}(?:\.[a-zA-Z_][a-zA-Z0-9_]{0,29}){0,9})#\}\}`)

// HydrateTools runs after planned tool identities have been validated. The
// model may choose variable bindings, never an alternative plugin release.
func (b Builder) HydrateTools(g Graph) {
	if len(b.Tools) == 0 {
		return
	}
	planned := map[string]Object{}
	for _, n := range b.Plan.Nodes {
		if n["node_type"] == "tool" {
			planned[text(n["id"])] = n
		}
	}
	for _, node := range g.Nodes {
		n := planned[text(node["id"])]
		data := obj(node["data"])
		if n == nil || data == nil {
			continue
		}
		t, _ := PlannedTool(n, b.Tools)
		if t == nil && obj(n["tool"]) == nil {
			t, _ = selectorKey(data).lookup(b.Tools)
		}
		if t == nil {
			continue
		}
		bindTool(data, *t, g.Nodes)
	}
}

func bindTool(data Object, t Tool, nodes []Object) {
	data["provider_id"], data["provider_name"], data["provider_type"] = t.Provider, t.Provider, t.Kind
	data["tool_name"], data["tool_label"] = t.Name, cmp.Or(t.Label, t.Name)
	data["tool_description"], data["tool_node_version"] = t.Description, "2"
	for key, value := range map[string]string{"plugin_id": t.Plugin, "plugin_unique_identifier": t.Identifier} {
		if value == "" {
			delete(data, key)
		} else {
			data[key] = value
		}
	}
	data["paramSchemas"] = cloneValue(t.Parameters)
	data["output_schema"] = cloneObject(t.Output)
	names, params, form := Object{}, Object{}, Object{}
	llm := map[string]bool{}
	for _, p := range t.Parameters {
		name := text(p["name"])
		if name == "" {
			continue
		}
		names[name] = ""
		if p["form"] != "form" {
			llm[name] = true
		}
	}
	for name, value := range obj(data["tool_parameters"]) {
		if llm[name] {
			params[name] = value
		}
	}
	for name, value := range obj(data["tool_configurations"]) {
		if _, known := names[name]; known && !llm[name] {
			form[name] = value
		}
	}
	for _, p := range t.Parameters {
		if name := text(p["name"]); name != "" && p["form"] == "form" && p["default"] != nil {
			setDefault(form, name, Object{"type": "constant", "value": cloneValue(p["default"])})
		}
	}
	data["params"], data["tool_parameters"], data["tool_configurations"] = names, params, form
	if nativeAPI(data) {
		normalizeStringBindings(params, t.Parameters, nodes)
	}
}

func nativeAPI(data Object) bool {
	if data["type"] != "tool" || data["provider_type"] != "api" {
		return false
	}
	provider := text(data["provider_id"])
	id, err := uuid.Parse(provider)
	return err == nil && id.String() == provider
}

func nameCounts(rows []Object, key string) map[string]int {
	counts := map[string]int{}
	for _, o := range rows {
		counts[text(o[key])]++
	}
	return counts
}

// Native API parameters declared as strings take mixed text. Only a
// unique, string-valued Start variable is known to be equivalent here.
func normalizeStringBindings(params Object, schemas, nodes []Object) {
	counts := nameCounts(nodes, "id")
	selectors := map[[2]string]bool{}
	for _, node := range nodes {
		id, data := text(node["id"]), obj(node["data"])
		if counts[id] != 1 || data["type"] != "start" {
			continue
		}
		variables := objects(data["variables"])
		fields := nameCounts(variables, "variable")
		for _, v := range variables {
			name := text(v["variable"])
			switch v["type"] {
			case "text-input", "paragraph", "select":
				if fields[name] == 1 {
					selectors[[2]string{id, name}] = true
				}
			}
		}
	}
	declared := nameCounts(schemas, "name")
	for _, p := range schemas {
		name := text(p["name"])
		if declared[name] != 1 || p["type"] != "string" || p["form"] != "llm" {
			continue
		}
		binding := obj(params[name])
		sel, _ := binding["value"].([]any)
		if binding["type"] != "variable" || len(sel) != 2 {
			continue
		}
		id, field := text(sel[0]), text(sel[1])
		ref := "{{#" + id + "." + field + "#}}"
		if selectors[[2]string{id, field}] && variableRef.FindString(ref) == ref && !strings.Contains(field, ".") {
			binding["type"], binding["value"] = "mixed", ref
		}
	}
}
