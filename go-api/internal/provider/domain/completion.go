package domain

import (
	"context"
	"encoding/json"
	"maps"
	"strconv"
	"strings"
)

type ModelResult struct {
	Model, Text, FinishReason, Fingerprint string
	Usage, Structured                      Object
	ToolCalls                              []Object
}

type LanguageModel interface {
	InvokeLLM(context.Context, LLMRequest, func(Chunk) error) error
}

// Complete collects a single response for blocking clients and supplies the
// same final usage and tool calls to streaming hosts. No partial completion is
// reported as successful after either the daemon or the consumer fails.
func Complete(ctx context.Context, client LanguageModel, r LLMRequest, emit func(Chunk) error) (ModelResult, error) {
	var result ModelResult
	var output strings.Builder
	calls := map[string]int{}
	err := client.InvokeLLM(ctx, r, func(chunk Chunk) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if emit != nil {
			if err := emit(chunk); err != nil {
				return err
			}
		}
		result.Model = chunk.Model
		if chunk.Fingerprint != "" {
			result.Fingerprint = chunk.Fingerprint
		}
		if chunk.Delta.Usage != nil {
			result.Usage = chunk.Delta.Usage
		}
		if chunk.Delta.FinishReason != "" {
			result.FinishReason = chunk.Delta.FinishReason
		}
		if chunk.Structured != nil {
			result.Structured = chunk.Structured
		}
		output.WriteString(chunk.Text())
		tools, _ := chunk.Delta.Message["tool_calls"].([]any)
		for i, item := range tools {
			call, ok := item.(Object)
			if !ok {
				return ErrProtocol
			}
			id, _ := call["id"].(string)
			index := strconv.Itoa(i)
			if n, ok := call["index"].(json.Number); ok {
				index = string(n)
			}
			key := "index:" + index
			found, exists := calls[key]
			if id != "" {
				found, exists = calls["id:"+id]
			}
			if !exists {
				found = len(result.ToolCalls)
				target := maps.Clone(call)
				target["function"] = Object{}
				result.ToolCalls = append(result.ToolCalls, target)
			}
			calls[key] = found
			if id != "" {
				calls["id:"+id] = found
			}
			dest := result.ToolCalls[found]["function"].(Object)
			fn, _ := call["function"].(Object)
			for k, v := range fn {
				if k == "arguments" {
					if s, ok := v.(string); ok {
						old, _ := dest[k].(string)
						dest[k] = old + s
						continue
					}
				}
				if v != nil && v != "" {
					dest[k] = v
				}
			}
		}
		return nil
	})
	if err != nil {
		return ModelResult{}, err
	}
	result.Text = output.String()
	return result, nil
}
