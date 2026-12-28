package domain

import (
	"context"
	"fmt"
	"strconv"
)

type TokenCounter interface {
	LLMTokens(context.Context, Model, []Object, []Object) (int, error)
}

func tokenLimit(v any) int {
	n, err := strconv.ParseInt(fmt.Sprint(v), 10, 32)
	if err != nil || n <= 0 {
		return 0
	}
	return int(n)
}

// HistoryBudget reserves the model's output parameter (which plugins can
// rename via use_template) and the tokens consumed by the fixed prompt.
func HistoryBudget(ctx context.Context, c TokenCounter, r LLMRequest, schema Object) (int, error) {
	props, _ := schema["model_properties"].(Object)
	size := tokenLimit(props["context_size"])
	if size == 0 {
		return 2000, nil
	}
	used, err := c.LLMTokens(ctx, r.Model, r.Messages, r.Tools)
	if err != nil {
		return 0, err
	}
	rules, _ := schema["parameter_rules"].([]any)
	reserve := 0
	for _, item := range rules {
		rule, _ := item.(Object)
		name, _ := rule["name"].(string)
		if name == "max_tokens" || rule["use_template"] == "max_tokens" {
			reserve = tokenLimit(r.Parameters[name])
			if reserve == 0 {
				reserve = tokenLimit(r.Parameters["max_tokens"])
			}
		}
	}
	return max(0, size-used-reserve), nil
}

// HistoryOffset follows TokenBufferMemory's per-message truncation. Token
// counts are model-specific and the last message is kept even if oversized.
func HistoryOffset(ctx context.Context, c TokenCounter, m Model, prompt []Object, budget int) (int, error) {
	for i := range prompt {
		n, err := c.LLMTokens(ctx, m, prompt[i:], nil)
		if err != nil {
			return 0, err
		}
		if n <= budget || i == len(prompt)-1 {
			return i, nil
		}
	}
	return 0, nil
}
