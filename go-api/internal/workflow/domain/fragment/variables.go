package fragment

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
)

func checkKeys(v any) error {
	switch x := v.(type) {
	case Object:
		for key, item := range x {
			switch key {
			case "api_key", "credential_id", "password", "secret", "__proto__", "constructor", "prototype":
				return errors.New("Cannot set internal properties or credentials.")
			}
			if err := checkKeys(item); err != nil {
				return err
			}
		}
	case []any:
		for _, item := range x {
			if err := checkKeys(item); err != nil {
				return err
			}
		}
	}
	return nil
}

func scalarMatches(typ string, value any) bool {
	switch typ {
	case "string":
		_, ok := value.(string)
		return ok
	case "number":
		switch n := value.(type) {
		case int, int64:
			return true
		case float64:
			return !math.IsInf(n, 0) && !math.IsNaN(n)
		case json.Number:
			_, err := n.Float64()
			return err == nil
		}
	case "boolean":
		_, ok := value.(bool)
		return ok
	case "object":
		return obj(value) != nil
	}
	return false
}

func initialValue(typ string, value any) (any, error) {
	if value == nil {
		switch typ {
		case "string":
			return "", nil
		case "number":
			return 0, nil
		case "boolean":
			return false, nil
		case "object":
			return Object{}, nil
		default:
			return []any{}, nil
		}
	}
	if scalarMatches(typ, value) {
		return cloneValue(value), nil
	}
	if items := list(value); items != nil && strings.HasPrefix(typ, "array[") && strings.HasSuffix(typ, "]") {
		element := typ[6 : len(typ)-1]
		if !slices.ContainsFunc(items, func(v any) bool { return !scalarMatches(element, v) }) {
			return cloneValue(items), nil
		}
	}
	return nil, fmt.Errorf("Initial value does not match %s.", typ)
}

func variableType(t string) bool {
	switch t {
	case "string", "number", "boolean", "object", "array[string]", "array[number]", "array[boolean]", "array[object]":
		return true
	}
	return false
}

// Only a loop declaration changes a node. Global variables are reported
// separately in the next diff, never materialized as workflow steps.
func (g *draftGraph) addVariable(op Operation) (string, error) {
	cfg := op.Config
	if err := checkKeys(cfg); err != nil {
		return "", err
	}
	name := text(cfg["name"])
	if !variableName.MatchString(name) {
		return "", errors.New("Variable name must start with a letter or underscore and use letters, digits or _.")
	}
	desc, ok := cfg["description"].(string)
	if _, exists := cfg["description"]; exists && (!ok || utf8.RuneCountInString(desc) > 255) {
		return "", errors.New("Variable description must be a string up to 255 characters.")
	}
	scope, sok := cfg["scope"].(string)
	typ, tok := cfg["value_type"].(string)
	src, sourceOK := cfg["value_source"].(string)
	if _, provided := cfg["value_source"]; !provided {
		src = "constant"
		sourceOK = true
	}
	if !sok || !tok || !sourceOK {
		return "", errors.New("Variable scope, value_type and value_source must be strings.")
	}
	if scope == "environment" && typ != "string" && typ != "number" {
		return "", errors.New("Environment variables only support string and number; secret variables are disallowed.")
	}
	if scope != "loop" && src != "constant" {
		return "", errors.New("Only loop variables support a variable initial value.")
	}
	if scope == "loop" {
		if op.ID == "" || global(op.ID) || op.ID == "rag" {
			return "", errors.New("Loop variables require a loop container.")
		}
		return g.addLoopVariable(op.ID, name, typ, src, cfg["value"])
	}
	var vars *[]Variable
	var label string
	switch scope {
	case "environment":
		vars = &g.environment
		label = "Environment"
	case "conversation":
		if !g.chat {
			return "", errors.New("Conversation variables require Chatflow.")
		}
		if !variableType(typ) {
			return "", errors.New("Unsupported conversation variable type.")
		}
		vars = &g.conversation
		label = "Conversation"
	default:
		return "", errors.New("Variable scope must be loop, conversation or environment.")
	}
	if slices.ContainsFunc(*vars, func(v Variable) bool { return v.Name == name }) {
		return "", fmt.Errorf("%s variable already exists: %s", label, name)
	}
	value, err := initialValue(typ, cfg["value"])
	if err != nil {
		return "", err
	}
	*vars = append(*vars, Variable{ID: uuid.NewString(), Name: name, Type: typ, Value: value, Description: desc})
	return "", nil
}

func (g *draftGraph) addLoopVariable(id, name, typ, src string, value any) (string, error) {
	n, err := g.node(id)
	if err != nil {
		return "", err
	}
	if n.Kind() != "loop" {
		return "", errors.New("Loop variables require a loop container.")
	}
	if !variableType(typ) {
		return "", errors.New("Unsupported loop variable type.")
	}
	vars := list(n.Data["loop_variables"])
	if _, ok := n.Data["loop_variables"]; ok && vars == nil {
		return "", errors.New("Malformed loop variables list.")
	}
	for _, v := range vars {
		if obj(v)["label"] == name {
			return "", fmt.Errorf("Loop variable already exists: %s", name)
		}
	}
	switch src {
	case "variable":
		path := pathParts(value)
		if len(path) < 2 || len(path) > 8 || slices.Contains(path, "") {
			return "", errors.New("Variable-initialized loop variables require a [node, output] selector.")
		}
		path[0] = g.resolve(path[0])
		value = arrayOf(path...)
	case "constant":
		value, err = initialValue(typ, value)
		if err != nil {
			return "", err
		}
	default:
		return "", errors.New("Loop variable value_source must be constant or variable.")
	}
	n.Data["loop_variables"] = append(vars, Object{"id": uuid.NewString(), "label": name, "var_type": typ, "value_type": src, "value": value})
	return n.ID, nil
}

func (g *draftGraph) replace(n *Node, old, next []string) error {
	if len(old) < 2 || len(next) < 2 {
		return errors.New("Expected two variable selectors.")
	}
	old = slices.Clone(old)
	next = slices.Clone(next)
	old[0], next[0] = g.resolve(old[0]), g.resolve(next[0])
	updated := obj(n.order.selectors(n.Data, "", func(path []string) []string {
		if g.resolve(path[0]) == old[0] && slices.Equal(path[1:], old[1:]) {
			return next
		}
		return path
	}))
	if n.Kind() == "assigner" {
		before := list(n.Data["items"])
		if before == nil {
			return errors.New("Invalid node settings. Inspect the node schema and correct the group.")
		}
		for i, v := range list(updated["items"]) {
			dest, exists := obj(before[i])["variable_selector"]
			if obj(v) == nil || !exists {
				return errors.New("Invalid node settings. Inspect the node schema and correct the group.")
			}
			obj(v)["variable_selector"] = dest
		}
	}
	if jsonText(updated) == jsonText(n.Data) {
		return errors.New("Consumer does not read that selector.")
	}
	n.Data = updated
	return nil
}
