package nodes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/langgenius/dify/go-api/internal/platform/errtext"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

type comparison struct {
	Operator string `json:"comparison_operator"`
	Value    any    `json:"value"`
}

type condition struct {
	comparison
	Selector engine.Selector `json:"variable_selector"`
	Sub      *fileConditions `json:"sub_variable_condition"`
}

type conditionGroup struct {
	Logic      string      `json:"logical_operator"`
	Conditions []condition `json:"conditions"`
}

type branch struct {
	ID string `json:"case_id"`
	conditionGroup
}

type fileConditions struct {
	Logic      string `json:"logical_operator"`
	Conditions []struct {
		Key string `json:"key"`
		comparison
	} `json:"conditions"`
}

func IfElse(ctx context.Context, in engine.Invocation, _ engine.Emit) (engine.Result, error) {
	var cfg struct {
		Cases []branch `json:"cases"`
		conditionGroup
	}
	if err := in.Node.Decode(&cfg); err != nil {
		return engine.Result{}, err
	}
	legacy := cfg.Cases == nil
	if legacy {
		cfg.Cases = []branch{{ID: "true", conditionGroup: cfg.conditionGroup}}
	}
	trace := []engine.Fields{}
	result := engine.Result{Handle: "false", Inputs: engine.Fields{"conditions": []engine.Fields{}}, Process: engine.Fields{"condition_results": trace}}
	matched := false
	for _, c := range cfg.Cases {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		inputs, checks, ok, err := c.evaluate(in.Variables)
		if err != nil {
			return result, &engine.NodeError{Message: err.Error()}
		}
		var group any = c
		if legacy {
			group = "default"
		}
		trace = append(trace, engine.Fields{"group": group, "results": checks, "final_result": ok})
		result.Process["condition_results"] = trace
		result.Inputs["conditions"] = inputs
		if ok {
			matched = true
			result.Handle = c.ID
			break
		}
	}
	result.Outputs = engine.Fields{"result": matched, "selected_case_id": result.Handle}
	result.Order = []string{"result", "selected_case_id"}
	if result.Handle == "" {
		result.Handle = "false"
	}
	return result, nil
}

// A short-circuited group never reads selectors in its remaining conditions.
// This also protects paths containing values from an unselected branch.
func (g conditionGroup) evaluate(pool engine.Reader) ([]engine.Fields, []bool, bool, error) {
	if g.Logic != "" && g.Logic != "or" && g.Logic != "and" {
		return nil, nil, false, fmt.Errorf("invalid logical operator: %s", g.Logic)
	}
	and := g.Logic != "or"
	inputs := []engine.Fields{}
	checks := []bool{}
	for _, c := range g.Conditions {
		v, ok := pool.Get(c.Selector)
		if !ok {
			return nil, nil, false, errtext.Errorf("Variable ['%s'] not found", strings.Join(c.Selector, "', '"))
		}
		actual := v.Raw()
		var match bool
		var err error
		switch {
		case v.Kind() == engine.ArrayFile && (c.Operator == "contains" || c.Operator == "not contains" || c.Operator == "all of"):
			if c.Sub == nil {
				return nil, nil, false, errtext.New("Sub variable is required")
			}
			match, err = c.Sub.evaluate(actual.([]any))
		case c.Operator == "exists" || c.Operator == "not exists":
			match, err = compare(actual, c.Operator, nil)
		default:
			expected, prepErr := prepareExpected(pool, v.Kind(), c.Value)
			if prepErr != nil {
				return nil, nil, false, prepErr
			}
			inputs = append(inputs, engine.Fields{"actual_value": actual, "expected_value": expected, "comparison_operator": c.Operator})
			match, err = compare(actual, c.Operator, expected)
		}
		if err != nil {
			return nil, nil, false, err
		}
		checks = append(checks, match)
		if match != and {
			return inputs, checks, match, nil
		}
	}
	return inputs, checks, and, nil
}

func prepareExpected(pool engine.Reader, kind engine.Kind, raw any) (any, error) {
	if s, ok := raw.(string); ok {
		raw = pool.Render(s).Text()
	}
	if raw == nil || (kind != engine.Boolean && kind != engine.ArrayBoolean) {
		return raw, nil
	}
	if list, ok := raw.([]any); ok {
		values := make([]any, len(list))
		for i, item := range list {
			val, err := asBool(item)
			if err != nil {
				return nil, err
			}
			values[i] = val
		}
		return values, nil
	}
	return asBool(raw)
}

func asBool(raw any) (bool, error) {
	if s, ok := raw.(string); ok {
		if !json.Valid([]byte(s)) {
			return false, errors.New("expected a boolean or integer")
		}
		d := json.NewDecoder(strings.NewReader(s))
		d.UseNumber()
		if err := d.Decode(&raw); err != nil {
			return false, err
		}
	}
	switch x := raw.(type) {
	case bool:
		return x, nil
	case json.Number:
		if n, err := x.Int64(); err == nil {
			return n != 0, nil
		}
	}
	return false, errors.New("expected a boolean or integer")
}

func extension(v any) any {
	if s, ok := v.(string); ok && s != "" && !strings.HasPrefix(s, ".") {
		return "." + s
	}
	return v
}

func (g fileConditions) evaluate(files []any) (bool, error) {
	and := g.Logic != "or"
	result := and
	for _, c := range g.Conditions {
		negated := strings.Contains(c.Operator, "not")
		match := negated
		expected := c.Value
		if c.Key == "extension" {
			if _, ok := expected.(string); !ok {
				return false, errtext.New("Expected value must be a string when key is FileAttribute.EXTENSION")
			}
			expected = extension(expected)
		}
		for _, item := range files {
			actual, ok := item.(engine.File).Attribute(c.Key)
			if !ok {
				return false, fmt.Errorf("unknown file attribute: %s", c.Key)
			}
			if c.Key == "extension" {
				actual = extension(actual)
			}
			ok, err := compare(actual, c.Operator, expected)
			if err != nil {
				return false, err
			}
			if ok != negated {
				match = ok
			}
		}
		if match != and {
			result = match
		}
	}
	return result, nil
}
