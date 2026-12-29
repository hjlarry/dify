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

func ContextSize(schema Object) int {
	props, _ := schema["model_properties"].(Object)
	return tokenLimit(props["context_size"])
}

// HistoryBudget reserves the model's output parameter (which plugins can
// rename via use_template) and the tokens consumed by the fixed prompt.
func HistoryBudget(ctx context.Context, c TokenCounter, r LLMRequest, schema Object) (int, error) {
	size := ContextSize(schema)
	if size == 0 {
		return 2000, nil
	}
	used, err := c.LLMTokens(ctx, r.Model, r.Messages, r.Tools)
	if err != nil {
		return 0, err
	}
	_, reserve := outputLimit(schema, r.Parameters)
	return max(0, size-used-reserve), nil
}

func outputLimit(schema, params Object) ([]string, int) {
	rules, _ := schema["parameter_rules"].([]any)
	reserve := 0
	var names []string
	for _, item := range rules {
		rule, _ := item.(Object)
		name, _ := rule["name"].(string)
		if name == "max_tokens" || rule["use_template"] == "max_tokens" {
			names = append(names, name)
			reserve = tokenLimit(params[name])
			if reserve == 0 {
				reserve = tokenLimit(params["max_tokens"])
			}
		}
	}
	return names, reserve
}

// FitOutput rechecks the complete prompt after memory and retrieval. Dify's
// direct app runner keeps a minimum response allowance of 16 tokens.
func FitOutput(ctx context.Context, c TokenCounter, r *LLMRequest, schema Object) error {
	size := ContextSize(schema)
	if size == 0 {
		return nil
	}
	used, err := c.LLMTokens(ctx, r.Model, r.Messages, r.Tools)
	if err != nil {
		return err
	}
	names, reserve := outputLimit(schema, r.Parameters)
	if used+reserve > size {
		if r.Parameters == nil {
			r.Parameters = Object{}
		}
		for _, k := range names {
			r.Parameters[k] = max(size-used, 16)
		}
	}
	return nil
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

// AgentHistory trims whole user turns. Truncating individual messages can
// strand a tool result without the assistant call that introduced its ID.
func AgentHistory(ctx context.Context, c TokenCounter, m Model, history []Object, budget int) ([]Object, error) {
	if len(history) == 0 || budget <= 0 {
		return nil, nil
	}
	size, err := c.LLMTokens(ctx, m, history, nil)
	if err != nil {
		return nil, err
	}
	if size <= budget {
		return history, nil
	}
	start := len(history)
	for i := len(history) - 1; i > 0; i-- {
		if history[i]["role"] != "user" {
			continue
		}
		size, err = c.LLMTokens(ctx, m, history[i:], nil)
		if err != nil {
			return nil, err
		}
		if size > budget {
			break
		}
		start = i
	}
	return history[start:], nil
}
