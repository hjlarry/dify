package fragment

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
)

var integerLiteral = regexp.MustCompile(`^-?[0-9]+$`)

func toolLiteral(typ, raw string) (any, error) {
	s := strings.TrimSpace(raw)
	short := func() string { return pyjson.Repr(fmt.Sprintf("%.32s", raw)) }
	switch typ {
	case "number":
		if integerLiteral.MatchString(s) {
			digits := strings.TrimLeft(strings.TrimPrefix(s, "-"), "0")
			if digits == "" {
				return 0, nil
			}
			if strings.HasPrefix(s, "-") {
				digits = "-" + digits
			}
			return json.Number(digits), nil
		}
		number, err := strconv.ParseFloat(s, 64)
		if math.IsInf(number, 0) || math.IsNaN(number) {
			return nil, errors.New("Tool numeric value must be finite.")
		}
		if err != nil {
			return nil, fmt.Errorf("Expected a numeric tool value, got %s.", short())
		}
		return number, nil
	case "boolean":
		switch strings.ToLower(s) {
		case "true":
			return true, nil
		case "false":
			return false, nil
		}
		return nil, fmt.Errorf("Expected a boolean tool value (true/false), got %s.", short())
	}
	return raw, nil
}

func (b bindings) tool(data Object) (Object, error) {
	params := obj(data["tool_parameters"])
	if params == nil {
		return nil, errors.New("Invalid node settings. Inspect the node schema and correct the group.")
	}
	config := obj(data["tool_configurations"])
	if config == nil {
		config = Object{}
		data["tool_configurations"] = config
	}
	schemas := map[string]Object{}
	for _, item := range list(data["paramSchemas"]) {
		if p := obj(item); p != nil {
			schemas[text(p["name"])] = p
		}
	}
	for _, name := range b.names {
		value := b.values[name]
		selector := b.selectors[name]
		schema := schemas[name]
		typ := cmp.Or(text(schema["type"]), "string")
		if typ == "secret-input" {
			return nil, errors.New("Cannot set secret tool parameters.")
		}
		if _, ok := params[name]; ok {
			switch {
			case selector != nil && typ != "string" && typ != "select":
				params[name] = Object{"type": "variable", "value": arrayOf(selector...)}
			case selector == nil && (typ == "number" || typ == "boolean" || typ == "select"):
				literal, err := toolLiteral(typ, value)
				if err != nil {
					return nil, err
				}
				params[name] = Object{"type": "constant", "value": literal}
			default:
				params[name] = Object{"type": "mixed", "value": value}
			}
		} else if schema["form"] == "form" {
			if selector != nil {
				return nil, fmt.Errorf("Tool configuration '%s' requires a literal value.", name)
			}
			literal, err := toolLiteral(typ, value)
			if err != nil {
				return nil, err
			}
			config[name] = Object{"type": "constant", "value": literal}
		} else {
			return nil, errors.New("Tool input must be a declared non-secret tool parameter.")
		}
	}
	maps.DeleteFunc(params, func(_ string, v any) bool { return v == nil })
	return data, nil
}
