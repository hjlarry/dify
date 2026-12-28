package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strconv"
	"strings"
)

// Kind distinguishes the runtime numeric types even though both are exposed
// as "number" in workflow definitions. The zero Value denotes a missing key.
type Kind string

const (
	Number       Kind = "number"
	Integer      Kind = "integer"
	Float        Kind = "float"
	String       Kind = "string"
	Secret       Kind = "secret"
	Boolean      Kind = "boolean"
	Object       Kind = "object"
	FileKind     Kind = "file"
	Null         Kind = "none"
	ArrayAny     Kind = "array[any]"
	ArrayString  Kind = "array[string]"
	ArrayNumber  Kind = "array[number]"
	ArrayBoolean Kind = "array[boolean]"
	ArrayObject  Kind = "array[object]"
	ArrayFile    Kind = "array[file]"
)

var (
	ErrType     = errors.New("variable type mismatch")
	ErrSelector = errors.New("invalid variable selector")
	ErrMissing  = errors.New("variable not found")
)

func (k Kind) Numeric() bool { return k == Integer || k == Float || k == Number }
func (k Kind) Array() bool {
	switch k {
	case ArrayAny, ArrayString, ArrayNumber, ArrayBoolean, ArrayObject, ArrayFile:
		return true
	}
	return false
}
func (k Kind) Exposed() Kind {
	if k.Numeric() {
		return Number
	}
	return k
}

// Value owns its immutable contents. Copies and node reads may share it.
// Construction and Raw detach all maps and slices at the API boundary.
type Value struct {
	kind  Kind
	data  any
	order *fieldOrder
}

func (v Value) Kind() Kind      { return v.kind }
func (v Value) Present() bool   { return v.kind != "" }
func (v Value) Sensitive() bool { return v.kind == Secret }
func (v Value) Raw() any        { return duplicate(v.data) }
func duplicate(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, item := range x {
			out[k] = duplicate(item)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = duplicate(item)
		}
		return out
	default:
		// Adapters may return typed slices and maps. Normalize those at
		// the event boundary to detach every nested mutable value.
		switch reflect.ValueOf(v).Kind() {
		case reflect.Array, reflect.Map, reflect.Slice:
			if data, err := normalizeValue(v, 0); err == nil {
				return data
			}
		}
		return v
	}
}

// NewValue infers Graphon scalar and array types. A regular JSON object
// resembling a file stays an object unless the host explicitly typed it.
func NewValue(raw any) (Value, error) {
	if selected, ok := raw.(selectedOutput); ok {
		raw = selected.write.Value
	}
	if v, ok := raw.(Value); ok {
		if !v.Present() {
			return Value{}, ErrMissing
		}
		return v, nil
	}
	data, err := normalizeValue(raw, 0)
	if err != nil {
		return Value{}, err
	}
	return Value{kind: infer(data), data: data}, nil
}

// Typed preserves explicitly declared empty arrays and secret strings.
func Typed(kind Kind, raw any) (Value, error) {
	if v, ok := raw.(Value); ok {
		if v.kind == kind || kind == Number && v.kind.Numeric() {
			return v, nil
		}
		if v.kind == Secret {
			return Value{}, ErrType
		}
		raw = v.data
	}
	v, err := NewValue(raw)
	if err != nil {
		return Value{}, err
	}
	if v.kind == kind || kind == Number && v.kind.Numeric() {
		return v, nil
	}
	switch {
	case kind == Secret && v.kind == String:
	case kind == Float && v.kind == Integer:
		switch x := v.data.(type) {
		case int64:
			v.data = float64(x)
		case json.Number:
			f, err := x.Float64()
			if err != nil {
				return Value{}, ErrType
			}
			v.data = f
		}
	case kind.Array() && v.kind.Array() && (kind == ArrayAny || len(v.data.([]any)) == 0):
	default:
		return Value{}, fmt.Errorf("%w: expected %s, got %s", ErrType, kind, v.kind)
	}
	v.kind = kind
	return v, nil
}

func normalizeValue(raw any, depth int) (any, error) {
	if depth > 128 {
		return nil, fmt.Errorf("%w: value nesting limit", ErrType)
	}
	switch x := raw.(type) {
	case selectedOutput:
		return x.write.Value.Raw(), nil
	case Value:
		if !x.Present() {
			return nil, ErrMissing
		}
		return x.Raw(), nil
	case nil, string, bool, int64:
		return x, nil
	case int:
		return int64(x), nil
	case float64:
		if math.IsInf(x, 0) || math.IsNaN(x) {
			return nil, ErrType
		}
		return x, nil
	case json.Number:
		if !json.Valid([]byte(x)) || len(x) == 0 {
			return nil, ErrType
		}
		if !strings.ContainsAny(string(x), ".eE") {
			if n, err := x.Int64(); err == nil {
				return n, nil
			}
			if _, err := x.Float64(); err != nil && !errors.Is(err, strconv.ErrRange) {
				return nil, ErrType
			}
			return x, nil
		}
		f, err := x.Float64()
		if err != nil {
			return nil, ErrType
		}
		return f, nil
	case File:
		return x, x.validate()
	case map[string]any:
		data := make(map[string]any, len(x))
		for k, item := range x {
			v, err := normalizeValue(item, depth+1)
			if err != nil {
				return nil, err
			}
			data[k] = v
		}
		return data, nil
	case []any:
		data := make([]any, len(x))
		for i, item := range x {
			v, err := normalizeValue(item, depth+1)
			if err != nil {
				return nil, err
			}
			data[i] = v
		}
		return data, nil
	}
	// Host adapters also supply typed slices (e.g. []File and []string).
	rv := reflect.ValueOf(raw)
	switch rv.Kind() {
	case reflect.Slice, reflect.Array:
		if rv.Type().Elem().Kind() == reflect.Uint8 {
			return nil, ErrType
		}
		data := make([]any, rv.Len())
		for i := range data {
			v, err := normalizeValue(rv.Index(i).Interface(), depth+1)
			if err != nil {
				return nil, err
			}
			data[i] = v
		}
		return data, nil
	case reflect.Map:
		if rv.Type().Key().Kind() != reflect.String {
			return nil, ErrType
		}
		data := make(map[string]any, rv.Len())
		it := rv.MapRange()
		for it.Next() {
			v, err := normalizeValue(it.Value().Interface(), depth+1)
			if err != nil {
				return nil, err
			}
			data[it.Key().String()] = v
		}
		return data, nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return rv.Int(), nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return normalizeValue(json.Number(strconv.FormatUint(rv.Uint(), 10)), depth)
	case reflect.Float32, reflect.Float64:
		return normalizeValue(rv.Float(), depth)
	case reflect.String:
		return rv.String(), nil
	case reflect.Bool:
		return rv.Bool(), nil
	}
	return nil, fmt.Errorf("%w: unsupported %T", ErrType, raw)
}

func infer(data any) Kind {
	switch x := data.(type) {
	case nil:
		return Null
	case int64, json.Number:
		return Integer
	case float64:
		return Float
	case string:
		return String
	case bool:
		return Boolean
	case File:
		return FileKind
	case map[string]any:
		return Object
	case []any:
		var kind Kind
		for _, v := range x {
			next := infer(v).Exposed()
			if kind != "" && kind != next {
				return ArrayAny
			}
			kind = next
		}
		switch kind {
		case String:
			return ArrayString
		case Boolean:
			return ArrayBoolean
		case Number:
			return ArrayNumber
		case Object:
			return ArrayObject
		case FileKind:
			return ArrayFile
		}
		return ArrayAny
	}
	return ""
}
