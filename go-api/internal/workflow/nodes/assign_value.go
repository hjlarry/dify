package nodes

import (
	"encoding/json"
	"math/big"
	"strconv"

	"github.com/langgenius/dify/go-api/internal/platform/errtext"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func zero(kind engine.Kind) any {
	if kind.Array() {
		return []any{}
	}
	if kind.Numeric() {
		return int64(0)
	}
	switch kind {
	case engine.String, engine.Secret:
		return ""
	case engine.Boolean:
		return false
	case engine.Object:
		return engine.Fields{}
	}
	return nil
}

func assignValue(current engine.Value, op string, raw any) (engine.Value, error) {
	kind := current.Kind()
	switch op {
	case "clear":
		raw = zero(kind)
	case "append", "extend", "remove-first", "remove-last":
		array, ok := current.Raw().([]any)
		if !ok {
			return engine.Value{}, engine.ErrType
		}
		switch op {
		case "append":
			array = append(array, raw)
		case "extend":
			next, ok := raw.([]any)
			if !ok {
				return engine.Value{}, engine.ErrType
			}
			array = append(array, next...)
		case "remove-first":
			if len(array) > 0 {
				array = array[1:]
			}
		case "remove-last":
			if len(array) > 0 {
				array = array[:len(array)-1]
			}
		}
		raw = array
	case "+=", "-=", "*=", "/=":
		rhs, err := engine.Typed(engine.Number, raw)
		if err != nil {
			return engine.Value{}, err
		}
		return arithmetic(current, rhs, op)
	case "set", "over-write":
		if kind == engine.Integer {
			kind = engine.Number
		}
	default:
		return engine.Value{}, engine.ErrType
	}
	return engine.Typed(kind, raw)
}

func arithmetic(a, b engine.Value, op string) (engine.Value, error) {
	if !a.Kind().Numeric() || !b.Kind().Numeric() {
		return engine.Value{}, engine.ErrType
	}
	if a.Kind() == engine.Integer && b.Kind() == engine.Integer && op != "/=" {
		x, ok := new(big.Int).SetString(a.Text(), 10)
		y, valid := new(big.Int).SetString(b.Text(), 10)
		if !ok || !valid {
			return engine.Value{}, engine.ErrType
		}
		switch op {
		case "+=":
			x.Add(x, y)
		case "-=":
			x.Sub(x, y)
		case "*=":
			x.Mul(x, y)
		}
		return engine.NewValue(json.Number(x.String()))
	}
	x, err := strconv.ParseFloat(a.Text(), 64)
	if err != nil {
		return engine.Value{}, err
	}
	y, err := strconv.ParseFloat(b.Text(), 64)
	if err != nil {
		return engine.Value{}, err
	}
	switch op {
	case "+=":
		x += y
	case "-=":
		x -= y
	case "*=":
		x *= y
	case "/=":
		if y == 0 {
			return engine.Value{}, errtext.New("Invalid input value 0")
		}
		x /= y
	}
	return engine.NewValue(x)
}
