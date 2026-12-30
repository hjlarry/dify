package fragment

import (
	"regexp"
	"slices"
	"strings"
)

var tokenPattern = regexp.MustCompile(`\{\{#([\pL\pN_-]+(?:\.[\pL\pN_-]+){1,7})#\}\}`)

func formatToken(selector []string) string { return "{{#" + strings.Join(selector, ".") + "#}}" }

func pathParts(v any) []string {
	if a, ok := v.([]string); ok {
		return slices.Clone(a)
	}
	a := list(v)
	if a == nil {
		return nil
	}
	parts := make([]string, len(a))
	for i, x := range a {
		var ok bool
		if parts[i], ok = x.(string); !ok {
			return nil
		}
	}
	return parts
}
func arrayOf(parts ...string) []any {
	a := make([]any, len(parts))
	for i, s := range parts {
		a[i] = s
	}
	return a
}

// Use the same traversal for discovery, alias resolution, moves and
// replacement. A list of strings in unrelated config is not a selector.
func selectors(value any, key string, visit func([]string) []string) any {
	return fieldOrder{}.selectors(value, key, visit)
}
func (order fieldOrder) selectors(value any, key string, visit func([]string) []string) any {
	switch v := value.(type) {
	case string:
		if !strings.Contains(v, "{{#") {
			return v
		}
		return tokenPattern.ReplaceAllStringFunc(v, func(s string) string {
			return formatToken(visit(strings.Split(s[3:len(s)-3], ".")))
		})
	case []string:
		return selectors(arrayOf(v...), key, visit)
	case []any:
		if strings.HasSuffix(key, "selector") || key == "variable" || key == "variables" || key == "query" {
			if parts := pathParts(v); len(parts) >= 2 {
				return arrayOf(visit(parts)...)
			}
		}
		result := make([]any, len(v))
		for i, item := range v {
			result[i] = order.item(i).selectors(item, key, visit)
		}
		return result
	case Object:
		variable := v["input_type"] == "variable" || v["type"] == "variable" || v["value_type"] == "variable"
		result := make(Object, len(v))
		for _, k := range order.keys(v) {
			child := k
			if variable && k == "value" {
				child = "selector"
			}
			result[k] = order.fields[k].selectors(v[k], child, visit)
		}
		return result
	default:
		return value
	}
}
func paths(data any) [][]string       { return fieldOrder{}.paths(data) }
func (n Node) references() [][]string { return n.order.paths(n.Data) }
func (order fieldOrder) paths(data any) [][]string {
	result := [][]string{}
	order.selectors(data, "", func(path []string) []string {
		result = append(result, path)
		return path
	})
	return result
}
func cloneValue(v any) any {
	switch x := v.(type) {
	case Object:
		out := make(Object, len(x))
		for k, item := range x {
			out[k] = cloneValue(item)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = cloneValue(item)
		}
		return out
	case []string:
		return slices.Clone(x)
	default:
		return v
	}
}
func merge(data, patch Object) {
	for k, v := range patch {
		if k != "outputs" && obj(v) != nil && obj(data[k]) != nil {
			merge(obj(data[k]), obj(v))
		} else {
			data[k] = cloneValue(v)
		}
	}
}
