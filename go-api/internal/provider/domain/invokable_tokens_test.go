package domain

import (
	"encoding/json"
	"testing"
)

func TestInvokableTokenLimits(t *testing.T) {
	for _, bad := range []any{nil, 0, -1, false, true, "100", 0.5, 1_000_000_001, json.Number("100.75")} {
		got := InvokableTokenLimits(Object{"model_properties": Object{"context_size": bad}, "parameter_rules": []any{Object{"name": "max_tokens", "max": bad, "default": 1024}}})
		if got["context_tokens"] != nil || got["max_output_tokens"] != nil || got["output_parameter"] != nil {
			t.Fatal(bad, got)
		}
	}
	got := InvokableTokenLimits(Object{"model_properties": Object{"context_size": json.Number("1e6")}, "parameter_rules": []any{
		Object{"name": "max_completion_tokens", "max": 16384}, Object{"name": "maxtoken", "max": 8192.0},
		Object{"name": "out", "max": json.Number("4096"), "use_template": "max_tokens"}, Object{"name": "max_tokens", "max": 4096}, Object{"name": "temperature", "max": 2}}})
	if got["context_tokens"] != 1_000_000 || got["max_output_tokens"] != 4096 || got["output_parameter"] != "out" {
		t.Fatal(got)
	}
}
