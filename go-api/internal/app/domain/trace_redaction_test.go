package domain

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestTraceRedaction(t *testing.T) {
	attrs := map[string]any{
		"gen_ai.prompt":              "prompt-private",
		"gen_ai.usage.output_tokens": float64(100),
		"llm.token_count.prompt":     "input-private",
		"gen_ai.tool.name":           "tool api_key=secret-private",
		"gen_ai.agent.name":          map[string]any{"label": "nested-private"},
		"extension":                  `{"events":[{"x-inner-api-key":"value-private","clientSecret":"key-private"}]}`,
		"tool_response":              `body {\"set_cookie\":\"session-private value\"} Basic dGVzdA==`,
	}
	encoded := func(capture bool) string {
		b, err := json.Marshal(safeTraceAttributes(attrs, capture))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if off := encoded(false); off != `{"gen_ai.tool.name":"tool api_key=[redacted]","gen_ai.usage.output_tokens":100}` {
		t.Fatal(off)
	}
	on := encoded(true)
	for _, secret := range []string{"session-private", "value-private", "key-private", "secret-private", "dGVzdA=="} {
		if strings.Contains(on, secret) {
			t.Fatal("unmasked credential")
		}
	}
	if !strings.Contains(on, "prompt-private") || !strings.Contains(on, "nested-private") || !strings.Contains(on, `"extension":{"events":[`) {
		t.Fatal(on)
	}
	if attrs["gen_ai.tool.name"] != "tool api_key=secret-private" {
		t.Fatal("modified original")
	}
}

func TestTraceRedactionBounds(t *testing.T) {
	if got := traceText(strings.Repeat("深", 16001)); got != strings.Repeat("深", 16000)+"[truncated]" {
		t.Fatal(len(got))
	}
	if items := sanitizeTrace(make([]any, 257), 0).([]any); len(items) != 256 {
		t.Fatal(len(items))
	}
	if sanitizeTrace(map[string]any{"x": "y"}, 13) != "[truncated]" {
		t.Fatal("depth")
	}
}
