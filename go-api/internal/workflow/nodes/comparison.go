package nodes

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/langgenius/dify/go-api/internal/platform/errtext"
)

func empty(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case bool:
		return !x
	case string:
		return x == ""
	case int64:
		return x == 0
	case float64:
		return x == 0
	case []any:
		return len(x) == 0
	case map[string]any:
		return len(x) == 0
	}
	return false
}

func contains(value, expected any) (bool, error) {
	if empty(value) {
		return false, nil
	}
	switch x := value.(type) {
	case string:
		var needle string
		switch s := expected.(type) {
		case string:
			needle = s
		case nil:
			needle = "None"
		case bool:
			if s {
				needle = "True"
			} else {
				needle = "False"
			}
		default:
			needle = fmt.Sprint(s)
		}
		return strings.Contains(x, needle), nil
	case []any:
		return slices.ContainsFunc(x, func(item any) bool { return reflect.DeepEqual(expected, item) }), nil
	}
	return false, errtext.New("Invalid actual value type: string or array")
}

func compare(value any, op string, expected any) (bool, error) {
	switch op {
	case "null", "not exists":
		return value == nil, nil
	case "not null", "exists":
		return value != nil, nil
	case "empty":
		return empty(value), nil
	case "not empty":
		return !empty(value), nil
	case "contains", "not contains":
		ok, err := contains(value, expected)
		return ok != (op == "not contains"), err
	case "in", "not in":
		if value == nil {
			return op == "not in", nil
		}
		items, ok := expected.([]any)
		if !ok {
			return false, errtext.New("Invalid expected value type: array")
		}
		found, err := contains(items, value)
		return found != (op == "not in"), err
	case "all of":
		items, ok := expected.([]any)
		if !ok {
			return false, errors.New("all of operator expects homogeneous list of strings or booleans")
		}
		if empty(value) {
			return false, nil
		}
		for _, item := range items {
			if found, err := contains(value, item); err != nil || !found {
				return false, nil
			}
		}
		return true, nil
	case "start with", "end with":
		if empty(value) {
			return false, nil
		}
		s, ok := value.(string)
		if !ok {
			return false, errtext.New("Invalid actual value type: string")
		}
		sub, ok := expected.(string)
		if !ok {
			return false, errtext.Errorf("Expected value must be a string for %s", strings.Replace(op, " ", "s", 1))
		}
		if op == "start with" {
			return strings.HasPrefix(s, sub), nil
		}
		return strings.HasSuffix(s, sub), nil
	case "is", "is not":
		if value == nil {
			return false, nil
		}
		switch value.(type) {
		case string, bool:
			return reflect.DeepEqual(value, expected) != (op == "is not"), nil
		}
		return false, errtext.New("Invalid actual value type: string or boolean")
	case "=", "≠", ">", "<", "≥", "≤":
		if value == nil {
			return false, nil
		}
		return compareNumber(value, op, expected)
	}
	return false, errtext.Errorf("Unsupported operator: %s", op)
}

func numericText(v any) string {
	switch x := v.(type) {
	case bool:
		if x {
			return "1"
		}
		return "0"
	case string:
		return strings.TrimSpace(x)
	}
	return fmt.Sprint(v)
}

func compareNumber(value any, op string, expected any) (bool, error) {
	equality := op == "=" || op == "≠"
	switch x := value.(type) {
	case bool:
		if equality {
			return (x == !empty(expected)) == (op == "="), nil
		}
	case int64, json.Number:
		// Equality in Graphon converts the expected literal to an integer
		// directly. Routing it through float64 would round large identifiers.
		if equality {
			a, ok := new(big.Int).SetString(numericText(value), 10)
			b, valid := new(big.Int).SetString(numericText(expected), 10)
			if !ok || !valid {
				return false, fmt.Errorf("invalid literal for int() with base 10: '%v'", expected)
			}
			return (a.Cmp(b) == 0) == (op == "="), nil
		}
	case float64:
	default:
		if equality {
			return false, errtext.New("Invalid actual value type: number or boolean")
		}
		return false, errtext.New("Invalid actual value type: number")
	}
	a, err := strconv.ParseFloat(numericText(value), 64)
	if err != nil {
		return false, err
	}
	b, err := strconv.ParseFloat(numericText(expected), 64)
	if err != nil {
		return false, errtext.Errorf("Cannot convert '%v' to number", expected)
	}
	switch op {
	case "=":
		return a == b, nil
	case "≠":
		return a != b, nil
	case ">":
		return a > b, nil
	case "<":
		return a < b, nil
	case "≥":
		return a >= b, nil
	default:
		return a <= b, nil
	}
}
