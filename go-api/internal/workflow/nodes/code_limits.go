package nodes

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

type CodeLimits struct {
	MinNumber, MaxNumber                  int64
	StringLength, Depth, Precision        int
	StringArray, NumberArray, ObjectArray int
}

func DefaultCodeLimits() CodeLimits {
	return CodeLimits{MaxNumber: math.MaxInt64, MinNumber: -math.MaxInt64, StringLength: 400000, Depth: 5, Precision: 20, StringArray: 30, NumberArray: 1000, ObjectArray: 30}
}

type codeField struct {
	Type     engine.Kind
	Children map[string]codeField
}

func validation(format string, args ...any) error {
	return &engine.NodeError{Type: "OutputValidationError", Message: fmt.Sprintf(format, args...)}
}

func (l CodeLimits) schema(schema map[string]codeField, depth int) error {
	if depth > l.Depth {
		return l.depthError()
	}
	for _, field := range schema {
		switch field.Type {
		case engine.Object, engine.ArrayObject:
			if field.Children != nil {
				if err := l.schema(field.Children, depth+1); err != nil {
					return err
				}
			}
		case engine.Number, engine.Boolean, engine.String, engine.ArrayBoolean, engine.ArrayString, engine.ArrayNumber:
		default:
			return validation("Invalid code output type: %s", field.Type)
		}
	}
	return nil
}

func (l CodeLimits) depthError() error {
	return &engine.NodeError{Type: "DepthLimitError", Message: fmt.Sprintf("Depth limit %d reached, object too deep.", l.Depth)}
}

func (l CodeLimits) object(ctx context.Context, values engine.Fields, schema map[string]codeField, prefix string, depth int) error {
	if depth > l.Depth {
		return l.depthError()
	}
	if schema != nil {
		for _, key := range slices.Sorted(maps.Keys(schema)) {
			if _, ok := values[key]; !ok {
				return validation("Output %s is missing.", prefix+key)
			}
		}
		if len(values) != len(schema) {
			return &engine.NodeError{Type: "CodeNodeError", Message: "Not all output parameters are validated."}
		}
	}
	for _, k := range slices.Sorted(maps.Keys(values)) {
		if err := ctx.Err(); err != nil {
			return err
		}
		value, err := l.field(ctx, values[k], schema[k], prefix+k, depth)
		if err != nil {
			return err
		}
		values[k] = value
	}
	return nil
}

func (l CodeLimits) field(ctx context.Context, v any, field codeField, path string, depth int) (any, error) {
	if v == nil {
		return nil, nil
	}
	kind := field.Type
	if kind == "" {
		switch v.(type) {
		case engine.Fields:
			kind = engine.Object
		case string:
			kind = engine.String
		case bool:
			kind = engine.Boolean
		case []any:
			kind = engine.ArrayAny
		default:
			kind = engine.Number
		}
	}
	switch kind {
	case engine.Object:
		m, ok := v.(engine.Fields)
		if !ok {
			return nil, validation("Output %s is not an object.", path)
		}
		return v, l.object(ctx, m, field.Children, path+".", depth+1)
	case engine.Boolean:
		if _, ok := v.(bool); !ok {
			return nil, validation("Output %s is not a boolean.", path)
		}
	case engine.Number:
		return l.number(v, path)
	case engine.String:
		text, ok := v.(string)
		if !ok {
			return nil, validation("Output %s must be a string.", path)
		}
		if utf8.RuneCountInString(text) > l.StringLength {
			return nil, validation("The length of output variable `%s` must be less than %d characters", path, l.StringLength)
		}
		return strings.ReplaceAll(text, "\x00", ""), nil
	default:
		items, ok := v.([]any)
		if !ok {
			return nil, validation("Output %s is not an array.", path)
		}
		if depth > l.Depth {
			return nil, l.depthError()
		}
		elem := codeField{Children: field.Children}
		limit := -1
		switch kind {
		case engine.ArrayObject:
			elem.Type, limit = engine.Object, l.ObjectArray
		case engine.ArrayBoolean:
			elem.Type = engine.Boolean
		case engine.ArrayString:
			elem.Type, limit = engine.String, l.StringArray
		case engine.ArrayNumber:
			elem.Type, limit = engine.Number, l.NumberArray
		}
		if limit >= 0 && len(items) > limit {
			return nil, validation("The length of output variable `%s` must be less than %d elements.", path, limit)
		}
		var previous engine.Kind
		for i, item := range items {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			next := depth
			if item == nil && elem.Type == engine.Number {
				return nil, validation("The element at index %d of output variable `%s` must be a number.", i, path)
			}
			if kind == engine.ArrayAny && item != nil {
				value, err := engine.NewValue(item)
				if err != nil {
					return nil, err
				}
				current := value.Kind().Exposed()
				if current.Array() {
					current = engine.ArrayAny
					next++
				}
				if previous != "" && previous != current {
					return nil, validation("Output %s is not a valid array. make sure all elements are of the same type.", path)
				}
				previous = current
			}
			parsed, err := l.field(ctx, item, elem, fmt.Sprintf("%s[%d]", path, i), next)
			if err != nil {
				return nil, err
			}
			items[i] = parsed
		}
	}
	return v, nil
}

func (l CodeLimits) number(v any, path string) (any, error) {
	inRange := false
	switch x := v.(type) {
	case bool:
		if x {
			v = int64(1)
		} else {
			v = int64(0)
		}
		return l.number(v, path)
	case int64:
		inRange = x >= l.MinNumber && x <= l.MaxNumber
	case json.Number:
		i, err := x.Int64()
		inRange = err == nil && i >= l.MinNumber && i <= l.MaxNumber
	case float64:
		inRange = listCompare(x, l.MinNumber) >= 0 && listCompare(x, l.MaxNumber) <= 0
		_, fraction, _ := strings.Cut(strconv.FormatFloat(x, 'f', -1, 64), ".")
		if len(fraction) > l.Precision {
			return nil, validation("Output variable `%s` has too high precision, it must be less than %d digits.", path, l.Precision)
		}
	default:
		return nil, validation("Output %s is not a number.", path)
	}
	if !inRange {
		return nil, validation("Output variable `%s` is out of range, it must be between %d and %d.", path, l.MinNumber, l.MaxNumber)
	}
	return v, nil
}
