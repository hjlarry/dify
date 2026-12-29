package domain

import (
	"strings"
	"testing"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

func TestSuggestionDefaults(t *testing.T) {
	type obj = provider.Object
	effort := obj{"name": "reasoning_effort", "options": []any{"low", "minimal", "high"}}
	for _, tc := range []struct {
		rules []any
		k     string
		v     any
	}{
		{[]any{effort}, "reasoning_effort", "minimal"},
		{[]any{effort, obj{"name": "thinking", "type": "boolean"}}, "thinking", false},
		{[]any{obj{"name": "thinking", "options": []any{"enabled", "disabled"}}, effort}, "thinking", "disabled"},
	} {
		p := SuggestionDefaults(obj{"parameter_rules": tc.rules})
		if len(p) != 3 || p[tc.k] != tc.v {
			t.Error(p)
		}
	}
	history := []obj{{"role": "user", "content": []any{obj{"type": "image", "base64_data": "private"}, obj{"type": "text", "data": "pic"}}}, {"role": "assistant", "content": "done"}}
	prompt := SuggestionPrompt(history, nil)
	if !strings.HasPrefix(prompt, "Human: [image]\npic\nAssistant: done\nPlease") || strings.Contains(prompt, "private") {
		t.Fatal(prompt)
	}
	for _, raw := range []string{"", "[bad] [\"x\"]", "[false,1,{}]"} {
		if q := SuggestionList(raw); q == nil || len(q) > 0 {
			t.Error(raw, q)
		}
	}
}
