package generation

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// Normalize performs deterministic editor repairs in dependency order.
// Topology must be final before layout. Selectors are repaired before
// Start variable types are inferred and passed to branch conditions.
func (g *Graph) Normalize(mode string) {
	g.sanitizeIDs()
	g.combineRetrievals()
	g.canvas()
	g.reconcile(mode)
	g.normalizeStart()
	for _, n := range g.Nodes {
		data := obj(n["data"])
		switch data["type"] {
		case "if-else":
			for _, c := range objects(data["cases"]) {
				normalizeConditions(c["conditions"], false)
			}
			normalizeConditions(data["conditions"], false)
		case "loop":
			normalizeConditions(data["break_conditions"], false)
		case "list-operator":
			normalizeConditions(obj(data["filter_by"])["conditions"], true)
		case "http-request":
			normalizeHTTP(data)
		case "parameter-extractor":
			if query, ok := data["query"].([]any); ok && len(query) == 1 {
				if sel, ok := query[0].([]any); ok && len(sel) >= 2 && allStrings(sel) {
					data["query"] = sel
				}
			}
		}
	}
	g.inferConditionTypes()
}

func allStrings(v []any) bool {
	for _, x := range v {
		if _, ok := x.(string); !ok {
			return false
		}
	}
	return true
}

func truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case Object:
		return len(x) > 0
	case []any:
		return len(x) > 0
	case []Object:
		return len(x) > 0
	}
	if n, ok := number(v); ok {
		return n != 0
	}
	return true
}

func (g Graph) normalizeStart() {
	var start Object
	for _, n := range g.Nodes {
		if obj(n["data"])["type"] == "start" {
			start = n
			break
		}
	}
	if start == nil {
		return
	}
	files := map[string]bool{}
	for _, n := range g.Nodes {
		data := obj(n["data"])
		sel, _ := data["variable_selector"].([]any)
		if data["type"] == "document-extractor" && len(sel) == 2 && sel[0] == start["id"] {
			name := text(sel[1])
			files[name] = files[name] || truthy(data["is_array_file"])
		}
	}
	for _, v := range objects(obj(start["data"])["variables"]) {
		if multiple, ok := files[text(v["variable"])]; ok && v["type"] != "file" && v["type"] != "file-list" {
			v["type"] = "file"
			if multiple {
				v["type"] = "file-list"
			}
			setDefault(v, "allowed_file_types", []any{"document"})
		}
		switch v["type"] {
		case "file", "file-list":
			normalizeFile(v)
		case "select":
			options := []any{}
			raw, _ := v["options"].([]any)
			for _, item := range raw {
				if strings.TrimSpace(text(item)) != "" {
					options = append(options, item)
				}
			}
			if len(options) == 0 {
				v["type"] = "text-input"
			}
			v["options"] = options
		}
	}
}

func normalizeFile(v Object) {
	extensions, ok := v["allowed_file_extensions"].([]any)
	if !ok {
		v["allowed_file_extensions"] = []any{}
	}
	raw, _ := v["allowed_file_types"].([]any)
	types := []any{}
	for _, kind := range raw {
		if kind != "custom" || len(extensions) > 0 {
			types = append(types, kind)
		}
	}
	if len(types) == 0 {
		types = []any{"document", "image", "audio", "video"}
	}
	v["allowed_file_types"] = types
	if methods, _ := v["allowed_file_upload_methods"].([]any); len(methods) == 0 {
		v["allowed_file_upload_methods"] = []any{"local_file", "remote_url"}
	}
}

func normalizeHTTP(data Object) {
	if auth := obj(data["authorization"]); auth != nil && !truthy(auth["type"]) {
		if truthy(obj(auth["config"])["api_key"]) {
			auth["type"] = "api-key"
		} else {
			auth["type"], auth["config"] = "no-auth", nil
		}
	}
	body := obj(data["body"])
	if body["type"] == "none" && truthy(body["data"]) {
		body["data"] = []any{}
		return
	}
	for _, item := range objects(body["data"]) {
		if item["type"] == "file" || item["type"] == "text" {
			continue
		}
		if truthy(item["file"]) {
			item["type"] = "file"
		} else {
			item["type"] = "text"
		}
	}
}

func conditionText(raw any) string {
	switch v := raw.(type) {
	case nil:
		return "None"
	case bool:
		if v {
			return "True"
		}
		return "False"
	case json.Number:
		if !strings.ContainsAny(v.String(), ".Ee") {
			return v.String()
		}
		if x, err := v.Float64(); err == nil {
			return conditionText(x)
		}
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	return fmt.Sprint(raw)
}

func normalizeConditions(raw any, filter bool) {
	for _, c := range objects(raw) {
		switch c["comparison_operator"] {
		case ">=":
			c["comparison_operator"] = "≥"
		case "<=":
			c["comparison_operator"] = "≤"
		}
		if v, ok := c["value"]; ok {
			switch x := v.(type) {
			case nil:
				if filter {
					c["value"] = ""
				}
			case []any:
				for j, item := range x {
					x[j] = conditionText(item)
				}
			case string, json.Number, float64, int:
				value := conditionText(x)
				op := c["comparison_operator"]
				if !filter && (op == "in" || op == "not in" || op == "all of") {
					c["value"] = []any{value}
				} else {
					c["value"] = value
				}
			}
		}
		normalizeConditions(obj(c["sub_variable_condition"])["conditions"], filter)
	}
}

var startTypes = map[string]string{
	"number": "number", "text-input": "string", "paragraph": "string", "select": "string", "url": "string",
	"checkbox": "boolean", "file": "file", "file-list": "array[file]",
}

var httpTypes = map[string]string{"body": "string", "status_code": "number", "headers": "object", "files": "array[file]"}

func (g Graph) inferConditionTypes() {
	known := map[reference]string{}
	counts := nameCounts(g.Nodes, "id")
	for _, n := range g.Nodes {
		id, data := text(n["id"]), obj(n["data"])
		if data["type"] == "start" {
			for _, v := range objects(data["variables"]) {
				if name, kind := text(v["variable"]), startTypes[text(v["type"])]; name != "" && kind != "" {
					known[reference{id, name}] = kind
				}
			}
		} else if counts[id] == 1 && nativeHTTP(data) {
			for name, kind := range httpTypes {
				known[reference{id, name}] = kind
			}
		}
	}
	for _, n := range g.Nodes {
		data := obj(n["data"])
		if data["type"] != "if-else" {
			continue
		}
		for _, branch := range objects(data["cases"]) {
			for _, c := range objects(branch["conditions"]) {
				sel, _ := c["variable_selector"].([]any)
				if len(sel) != 2 || truthy(c["varType"]) {
					continue
				}
				if kind := known[reference{text(sel[0]), text(sel[1])}]; kind != "" {
					c["varType"] = kind
				}
			}
		}
	}
}
