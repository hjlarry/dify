package domain

import (
	"encoding/json"
	"testing"
)

func TestCallTerminalFormat(t *testing.T) {
	v := CallTerminal{Key: "native:2", Status: "succeeded", Output: true}
	if fp, err := v.Fingerprint(); err != nil || fp != "bb3d78d637eaf36173310ca96a6c71727c7d969db3d4f9f77c2f7575deaf221f" {
		t.Fatal(fp, err)
	}
	formats := map[string]any{"json_object": map[string]any{}, "json_array": []any{}, "text": "123", "number": json.Number("1.0"), "boolean": true, "": nil}
	for kind, item := range formats {
		v.Output = item
		for name := range formats {
			if v.Matches(name) != (name == "" || name == kind) {
				t.Errorf("kind %q format %q", kind, name)
			}
		}
	}
}

func TestNativeCallTerminal(t *testing.T) {
	for _, tc := range []struct{ input, format, want string }{
		{"  \x60\x60\x60JSON\n{\"x\": 1}\n\x60\x60\x60", "json_object", `{"x":1}`},
		{"[1,2]", "json_array", "[1,2]"}, {" [1] ", "number", `" [1] "`},
		{"true", "boolean", "true"}, {"false", "number", `"false"`}, {"1e999", "number", `"1e999"`},
		{"1.75", "text", `"1.75"`}, {" 1.75 ", "number", "1.75"}, {"NaN", "number", `"NaN"`}, {"{}", "", `"{}"`},
	} {
		event := AgentEvent{Type: "run_succeeded", Data: map[string]any{"output": tc.input, "agent_call_input_gap_reason": "parent_input_timeout"}}
		v, err := NativeCallTerminal(event, tc.format)
		raw, _ := json.Marshal(v.Output)
		if err != nil || string(raw) != tc.want || v.Reason != "parent_input_timeout" || v.Key != "native:run_succeeded" {
			t.Fatal(tc, v, err)
		}
	}
	for reason, want := range map[string]string{"InvokeTimeoutError": "native_model_provider_timeout", "InvokeRateLimitError": "native_model_rate_limited", "raw private content": "native_execution_failed"} {
		v, err := NativeCallTerminal(AgentEvent{Type: "run_failed", ID: "4-0", Data: map[string]any{"error": "secret", "reason": reason}}, "")
		if err != nil || v.Key != "native:4-0" || v.Reason != want || v.Output != nil {
			t.Fatal(v, err)
		}
	}
}
