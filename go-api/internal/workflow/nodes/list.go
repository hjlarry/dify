package nodes

import (
	"cmp"
	"context"
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"

	"github.com/langgenius/dify/go-api/internal/platform/errtext"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

type listCondition struct {
	Key   string
	Op    string `json:"comparison_operator"`
	Value any
}
type listOptions struct {
	Variable engine.Selector
	Filter   struct {
		Enabled    bool
		Conditions []listCondition
	} `json:"filter_by"`
	Extract struct {
		Enabled bool
		Serial  string
	} `json:"extract_by"`
	Order struct {
		Enabled    bool
		Key, Value string
	} `json:"order_by"`
	Limit struct {
		Enabled bool
		Size    int
	}
}

func ListOperator(ctx context.Context, in engine.Invocation, _ engine.Emit) (engine.Result, error) {
	var cfg listOptions
	cfg.Limit.Size = -1
	cfg.Extract.Serial = "1"
	if err := in.Node.Decode(&cfg); err != nil {
		return engine.Result{}, err
	}
	v, found := in.Variables.Get(cfg.Variable)
	if !found {
		return engine.Result{}, errtext.Errorf("Variable not found for selector: ['%s']", strings.Join(cfg.Variable, "', '"))
	}
	kind := v.Kind()
	input := v.Raw()
	var values []any
	if empty(input) {
		input, values = []any{}, []any{}
		if !kind.Array() {
			kind = engine.ArrayAny
		}
	} else {
		switch kind {
		case engine.ArrayNumber, engine.ArrayString, engine.ArrayBoolean, engine.ArrayFile:
			values = slices.Clone(input.([]any))
		default:
			return engine.Result{}, errtext.Errorf("Variable ['%s'] is not a supported array type: %s", strings.Join(cfg.Variable, "', '"), kind)
		}
	}
	out := engine.Result{Inputs: engine.Fields{"variable": input}, Process: engine.Fields{"variable": input}}
	if len(values) > 0 {
		var err error
		values, err = cfg.apply(ctx, in.Variables, kind, values)
		if err != nil {
			return out, err
		}
	}
	result, err := engine.Typed(kind, values)
	if err != nil {
		return out, err
	}
	var first, last any
	if len(values) > 0 {
		first = values[0]
		last = values[len(values)-1]
	}
	var selected any = result
	if v.Kind().Array() {
		selected = engine.SelectedOutput(in.Variables, cfg.Variable, result)
	}
	out.Outputs = engine.Fields{"result": selected, "first_record": first, "last_record": last}
	out.Order = []string{"result", "first_record", "last_record"}
	return out, nil
}

func (c listOptions) apply(ctx context.Context, r engine.Reader, kind engine.Kind, values []any) ([]any, error) {
	if c.Filter.Enabled {
		for _, cond := range c.Filter.Conditions {
			if cond.Op == "" {
				cond.Op = "contains"
			}
			if cond.Value == nil {
				cond.Value = ""
			}
			if s, ok := cond.Value.(string); ok {
				cond.Value = r.Render(s).Text()
			}
			filtered := values[:0]
			for _, v := range values {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				match, err := cond.match(v)
				if err != nil {
					return nil, err
				}
				if match {
					filtered = append(filtered, v)
				}
			}
			values = filtered
		}
	}
	if c.Extract.Enabled {
		serial, err := strconv.Atoi(strings.TrimSpace(r.Render(c.Extract.Serial).Text()))
		if err != nil {
			return nil, err
		}
		if serial < 1 {
			return nil, errtext.Errorf("Invalid serial index: must be >= 1, got %d", serial)
		}
		if serial > len(values) {
			return nil, errtext.Errorf("Invalid serial index: must be <= %d, got %d", len(values), serial)
		}
		values = values[serial-1 : serial]
	}
	if c.Order.Enabled {
		if c.Order.Value != "" && c.Order.Value != "asc" && c.Order.Value != "desc" {
			return nil, errtext.Errorf("Invalid order: %s", c.Order.Value)
		}
		if kind == engine.ArrayFile {
			if _, ok := listKey(engine.File{}, c.Order.Key); !ok {
				return nil, errtext.Errorf("Invalid order key: %s", c.Order.Key)
			}
		}
		slices.SortStableFunc(values, func(a, b any) int {
			x, _ := listKey(a, c.Order.Key)
			y, _ := listKey(b, c.Order.Key)
			if c.Order.Value == "desc" {
				x, y = y, x
			}
			return listCompare(x, y)
		})
	}
	if c.Limit.Enabled && c.Limit.Size >= 0 {
		values = values[:min(len(values), c.Limit.Size)]
	}
	return values, ctx.Err()
}

func listKey(item any, key string) (any, bool) {
	f, ok := item.(engine.File)
	if !ok {
		return item, true
	}
	if key == "url" {
		return f.RemoteURL, true
	}
	v, valid := f.Attribute(key)
	if v == nil {
		v = ""
	}
	return v, valid
}

func listCompare(a, b any) int {
	switch x := a.(type) {
	case string:
		return strings.Compare(x, b.(string))
	case bool:
		if x == b.(bool) {
			return 0
		}
		if x {
			return 1
		}
		return -1
	case int64:
		if y, ok := b.(int64); ok {
			return cmp.Compare(x, y)
		}
	case float64:
		if y, ok := b.(float64); ok {
			return cmp.Compare(x, y)
		}
	}
	// Mixed integers and decimals must not sort 2^53 and 2^53+1 as equal.
	x, _ := new(big.Rat).SetString(numericText(a))
	y, _ := new(big.Rat).SetString(numericText(b))
	return x.Cmp(y)
}

func (c listCondition) match(item any) (bool, error) {
	v, ok := listKey(item, c.Key)
	if !ok {
		return false, errtext.Errorf("Invalid key: %s", c.Key)
	}
	if _, file := item.(engine.File); file && (c.Key == "type" || c.Key == "transfer_method") && c.Op != "in" && c.Op != "not in" {
		return false, errtext.Errorf("Invalid condition: %s", c.Op)
	}
	switch x := v.(type) {
	case string:
		text, ok := c.Value.(string)
		if !ok {
			if c.Op == "in" || c.Op == "not in" {
				return compare(v, c.Op, c.Value)
			}
			return false, engine.ErrType
		}
		switch c.Op {
		case "in", "not in":
			return strings.Contains(text, x) != (c.Op == "not in"), nil
		case "contains", "not contains":
			return strings.Contains(x, text) != (c.Op == "not contains"), nil
		case "start with":
			return strings.HasPrefix(x, text), nil
		case "end with":
			return strings.HasSuffix(x, text), nil
		case "empty", "not empty", "is", "is not":
			return compare(x, c.Op, text)
		}
	case bool:
		if _, ok := c.Value.(bool); !ok {
			return false, engine.ErrType
		}
		if c.Op == "is" || c.Op == "is not" {
			return compare(x, c.Op, c.Value)
		}
	default:
		text, ok := c.Value.(string)
		if !ok {
			return false, engine.ErrType
		}
		switch c.Op {
		case "=", "≠", "<", "≤", ">", "≥":
			value, err := strconv.ParseFloat(strings.TrimSpace(text), 64)
			if err != nil {
				return false, err
			}
			if math.IsNaN(value) || math.IsInf(value, 0) {
				return false, engine.ErrType
			}
			order := listCompare(v, value)
			switch c.Op {
			case "=":
				return order == 0, nil
			case "≠":
				return order != 0, nil
			case "<":
				return order < 0, nil
			case ">":
				return order > 0, nil
			case "≤":
				return order <= 0, nil
			case "≥":
				return order >= 0, nil
			}
		}
	}
	return false, errtext.Errorf("Invalid condition: %s", c.Op)
}
