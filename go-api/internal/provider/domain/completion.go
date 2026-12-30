package domain

import (
	"context"
	"strings"

	"github.com/google/uuid"
)

type ModelResult struct {
	Model, Text, FinishReason, Fingerprint string
	Usage, Structured                      Object
	ToolCalls                              []Object
	blocks                                 []any
	opaque                                 any
}

type LanguageModel interface {
	InvokeLLM(context.Context, LLMRequest, func(Chunk) error) error
}

// Complete collects a single response for blocking clients and supplies the
// same final usage and tool calls to streaming hosts. No partial completion is
// reported as successful after either the daemon or the consumer fails.
func Complete(ctx context.Context, client LanguageModel, r LLMRequest, emit func(Chunk) error) (ModelResult, error) {
	return collectCompletion(ctx, client, r, emit, nil)
}

// StreamCalls observes complete and in-progress tool calls after each
// provider delta. The view is read-only and valid until the callback
// returns. Consumers retaining a call must copy the fields they need.
func StreamCalls(ctx context.Context, client LanguageModel, r LLMRequest, observe func(Chunk, []Object) error) (ModelResult, error) {
	return collectCompletion(ctx, client, r, nil, observe)
}

func collectCompletion(ctx context.Context, client LanguageModel, r LLMRequest, emit func(Chunk) error, observe func(Chunk, []Object) error) (ModelResult, error) {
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
		message := chunk.Delta.Message
		if state := message["opaque_body"]; state != nil {
			result.opaque = state
		}
		switch content := message["content"].(type) {
		case string:
			if len(result.blocks) > 0 && content != "" {
				result.blocks = append(result.blocks, textBlock(content))
			}
		case []any:
			if len(content) > 0 {
				if len(result.blocks) == 0 && output.Len() > 0 {
					result.blocks = append(result.blocks, textBlock(output.String()))
				}
				result.blocks = append(result.blocks, content...)
			}
		}
		output.WriteString(chunk.Text())
		tools, _ := message["tool_calls"].([]any)
		for _, item := range tools {
			call, _ := item.(Object)
			if err := result.mergeCall(calls, call); err != nil {
				return err
			}
		}
		if observe != nil {
			return observe(chunk, result.ToolCalls)
		}
		return nil
	})
	if err != nil {
		return ModelResult{}, err
	}
	result.Text = output.String()
	return result, nil
}

func textBlock(text string) Object { return Object{"type": "text", "data": text} }

// Assistant retains provider continuation state and mixed content blocks
// only for the next model round. Neither belongs in the displayed answer.
func (r ModelResult) Assistant() Object {
	message := Object{"role": "assistant", "content": r.Text}
	if len(r.blocks) > 0 {
		message["content"] = r.blocks
	}
	if r.opaque != nil {
		message["opaque_body"] = r.opaque
	}
	if len(r.ToolCalls) > 0 {
		message["tool_calls"] = r.ToolCalls
	}
	return message
}

// Graphon sends named snapshots and unnamed argument fragments. Fragments
// without an ID belong to the most recently introduced call.
func (r *ModelResult) mergeCall(index map[string]int, delta Object) error {
	fn, ok := delta["function"].(Object)
	if !ok {
		return ErrProtocol
	}
	name, _ := fn["name"].(string)
	args, valid := fn["arguments"].(string)
	if !valid && fn["arguments"] != nil {
		return ErrProtocol
	}
	id, _ := delta["id"].(string)
	if id == "" && name != "" {
		id = "chatcmpl-tool-" + strings.ReplaceAll(uuid.NewString(), "-", "")
	}
	i, found := index[id]
	switch {
	case id == "":
		i = len(r.ToolCalls) - 1
		if i < 0 {
			return ErrProtocol
		}
	case !found:
		i = len(r.ToolCalls)
		index[id] = i
		r.ToolCalls = append(r.ToolCalls, Object{"id": id, "type": "function", "function": Object{"name": "", "arguments": ""}})
	}
	call := r.ToolCalls[i]
	if typ, _ := delta["type"].(string); typ != "" {
		call["type"] = typ
	}
	target := call["function"].(Object)
	if name != "" {
		target["name"], target["arguments"] = name, args
	} else {
		target["arguments"] = target["arguments"].(string) + args
	}
	return nil
}
