package domain

import (
	"cmp"
	"encoding/json"
	"fmt"
	"math"
)

func ProductError(status int, body Object, jsonType bool) error {
	failure := &ProductFailure{Status: status}
	if jsonType {
		raw, _ := body["failure"].(Object)
		failure.Details = publicProductFailure(raw)
	}
	switch status {
	case 400, 403, 409, 413, 422, 429, 503, 504:
		failure.Violations = productViolations(body)
	case 404:
		if !jsonType {
			return ErrRetrieval
		}
	default:
		if failure.Details == nil {
			return ErrRetrieval
		}
		failure.Status = 0
	}
	return failure
}

func publicProductFailure(raw Object) Object {
	if safeFailure(raw) == "" {
		return nil
	}
	code, category := raw["code"].(string), raw["category"].(string)
	out := Object{"category": category, "code": code, "message": cmp.Or(publicFailures.Messages[code], publicFailures.Categories[category])}
	for key, value := range raw {
		if value == nil || key == "message" {
			continue
		}
		switch key {
		case "retry_policy":
			key = "retryPolicy"
		case "trace_id":
			key = "traceId"
		}
		if _, dup := out[key]; dup && key != "category" && key != "code" {
			return nil
		}
		out[key] = value
	}
	return out
}

func finiteLimit(v any) bool {
	var f float64
	switch n := v.(type) {
	case json.Number:
		var err error
		f, err = n.Float64()
		if err != nil {
			return false
		}
	case float64:
		f = n
	case int:
		return n >= 0
	default:
		return false
	}
	return f >= 0 && !math.IsInf(f, 0)
}

func productViolations(body Object) []Object {
	items, ok := body["violations"].([]any)
	if !ok {
		nested, _ := body["error"].(Object)
		items, _ = nested["issues"].([]any)
	}
	var result []Object
	for _, raw := range items[:min(len(items), 20)] {
		item, _ := raw.(Object)
		switch item["limit"] {
		case "maxRetrievalSteps", "maxScannedResources", "maxToolCalls", "timeoutMs":
			if finiteLimit(item["estimatedValue"]) && finiteLimit(item["limitValue"]) {
				result = append(result, Object{"limit": item["limit"], "estimatedValue": item["estimatedValue"], "limitValue": item["limitValue"]})
			}
		default:
			path, ok := item["path"].([]any)
			code, _ := item["code"].(string)
			if !ok || !publicFieldCode.MatchString(code) {
				continue
			}
			path = path[:min(len(path), 8)]
			field := make([]string, 0, len(path))
			for _, p := range path {
				switch p.(type) {
				case string, json.Number, float64, int:
					r := []rune(fmt.Sprint(p))
					field = append(field, string(r[:min(len(r), 128)]))
				default:
					field = nil
				}
				if field == nil {
					break
				}
			}
			if field != nil {
				result = append(result, Object{"field": field, "type": code})
			}
		}
	}
	return result
}
