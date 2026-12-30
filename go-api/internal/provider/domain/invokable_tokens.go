package domain

import (
	"encoding/json"
	"math"
)

func modelLimit(value any) int {
	var n float64
	switch v := value.(type) {
	case int:
		n = float64(v)
	case int64:
		n = float64(v)
	case float64:
		n = v
	case json.Number:
		var err error
		if n, err = v.Float64(); err != nil {
			return 0
		}
	default:
		return 0
	}
	if n > 0 && n <= 1_000_000_000 && n == math.Trunc(n) {
		return int(n)
	}
	return 0
}

// InvokableTokenLimits exposes only declared bounds. When several aliases
// control output length, keep the tightest maximum and its parameter name.
func InvokableTokenLimits(schema Object) Object {
	if schema == nil {
		return nil
	}
	result := Object{"context_tokens": nil, "max_output_tokens": nil, "output_parameter": nil}
	props, _ := schema["model_properties"].(Object)
	if n := modelLimit(props["context_size"]); n > 0 {
		result["context_tokens"] = n
	}
	rules, _ := schema["parameter_rules"].([]any)
	best := 0
	for _, v := range rules {
		rule, _ := v.(Object)
		name, _ := rule["name"].(string)
		switch name {
		case "max_tokens", "max_output_tokens", "max_completion_tokens", "maxtoken":
		default:
			if name == "" || rule["use_template"] != "max_tokens" {
				continue
			}
		}
		if n := modelLimit(rule["max"]); n > 0 && (best == 0 || n < best) {
			best = n
			result["max_output_tokens"] = n
			result["output_parameter"] = name
		}
	}
	return result
}
