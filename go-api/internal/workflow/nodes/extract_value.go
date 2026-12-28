package nodes

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

// Graphon checks the uncoerced response first. A malformed response still
// produces typed downstream defaults and a diagnostic, unlike a failed RPC.
func checkParameters(params []parameter, data engine.Fields) string {
	if len(params) != len(data) {
		return "Invalid number of parameters"
	}
	for _, p := range params {
		raw, ok := data[p.Name]
		if !ok && p.Required {
			return "Parameter " + p.Name + " is required"
		}
		if !p.accepts(raw) {
			v, _ := engine.NewValue(raw)
			kind := v.Kind()
			python := map[engine.Kind]string{engine.Boolean: "bool", engine.Integer: "int", engine.Float: "float", engine.String: "str", engine.Object: "dict", engine.Null: "NoneType"}[kind]
			if kind.Array() {
				python = "list"
			}
			text := v.Diagnostic()
			return fmt.Sprintf("Invalid value for parameter %s, expected segment type: %s, actual_type: %s, python_type: <class '%s'>, value: %s", p.Name, p.Type, kind, python, text)
		}
		if p.Type == engine.String && len(p.Options) > 0 && !slices.Contains(p.Options, raw.(string)) {
			return "Invalid `select` value for parameter " + p.Name
		}
	}
	return ""
}

func (p parameter) accepts(raw any) bool {
	if p.Type.Array() {
		items, ok := raw.([]any)
		if !ok {
			return false
		}
		element := parameter{Type: p.element()}
		for _, item := range items {
			if !element.accepts(item) {
				return false
			}
		}
		return true
	}
	if p.Type == engine.Number {
		if _, ok := raw.(bool); ok {
			return true
		}
	}
	_, err := engine.Typed(p.Type, raw)
	return err == nil
}

func (p parameter) transform(raw any) (any, error) {
	if !p.Type.Array() {
		if val, ok := converted(p.Type, raw, false); ok {
			return val, nil
		}
		return zero(p.Type), nil
	}
	items, _ := raw.([]any)
	values := make([]any, 0, len(items))
	for _, item := range items {
		if v, ok := converted(p.element(), item, true); ok {
			values = append(values, v)
		}
	}
	return engine.Typed(p.Type, values)
}

func converted(kind engine.Kind, raw any, array bool) (any, bool) {
	if n, ok := raw.(json.Number); ok {
		val, err := engine.NewValue(n)
		if err != nil {
			return nil, false
		}
		raw = val.Raw()
	}
	switch kind {
	case engine.Number:
		switch n := raw.(type) {
		case bool:
			if n {
				return int64(1), true
			}
			return int64(0), true
		case int64, float64:
			return n, true
		case string:
			n = strings.TrimSpace(n)
			if strings.Contains(n, ".") {
				f, err := strconv.ParseFloat(n, 64)
				return f, err == nil && !math.IsInf(f, 0) && !math.IsNaN(f)
			}
			i, err := strconv.ParseInt(n, 10, 64)
			return i, err == nil
		}
	case engine.Boolean:
		switch b := raw.(type) {
		case bool:
			return b, true
		case int64:
			return b != 0, !array
		}
	case engine.String:
		s, ok := raw.(string)
		return s, ok
	case engine.Object:
		m, ok := raw.(engine.Fields)
		return m, ok
	}
	return nil, false
}
