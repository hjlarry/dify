package domain

import (
	"context"
	"errors"
	"slices"
	"testing"
)

type callSequence []Chunk

func (events callSequence) InvokeLLM(_ context.Context, _ LLMRequest, emit func(Chunk) error) error {
	for _, v := range events {
		if err := emit(v); err != nil {
			return err
		}
	}
	return nil
}

func toolDelta(id, name, args string) Chunk {
	var c Chunk
	c.Delta.Message = Object{"tool_calls": []any{Object{"id": id, "type": "function", "function": Object{"name": name, "arguments": args}}}}
	return c
}

func TestStreamCalls(t *testing.T) {
	var final Chunk
	final.Delta.FinishReason = "tool_calls"
	final.Delta.Usage = Object{"completion_tokens": 12}
	final.Delta.Message = Object{"opaque_body": "continuation"}
	chunks := callSequence{
		toolDelta("a", "emit_operation", `{"id":`),
		toolDelta("b", "final_result", "{"),
		toolDelta("a", "", `"m"}`),
		toolDelta("b", "", "}"),
		toolDelta("a", "emit_operation", `{"id":"another"}`), final,
	}
	var seen []string
	result, err := StreamCalls(t.Context(), chunks, LLMRequest{}, func(c Chunk, calls []Object) error {
		args := ""
		for _, call := range calls {
			args += call["function"].(Object)["arguments"].(string)
		}
		seen = append(seen, args)
		return nil
	})
	if err != nil || !slices.Equal(seen, []string{`{"id":`, `{"id":{`, `{"id":"m"}{`, `{"id":"m"}{}`, `{"id":"another"}{}`, `{"id":"another"}{}`}) {
		t.Fatal(err, seen)
	}
	if result.Assistant()["opaque_body"] != "continuation" || result.FinishReason != "tool_calls" || result.Usage["completion_tokens"] != 12 {
		t.Fatal(result)
	}
	stop := errors.New("consumer closed")
	count := 0
	result, err = StreamCalls(t.Context(), chunks, LLMRequest{}, func(Chunk, []Object) error { count++; return stop })
	if !errors.Is(err, stop) || count != 1 || len(result.ToolCalls) != 0 {
		t.Fatal(result, err)
	}
	if _, err := StreamCalls(t.Context(), callSequence{toolDelta("", "", "}")}, LLMRequest{}, func(Chunk, []Object) error { t.Fatal("malformed continuation emitted"); return nil }); !errors.Is(err, ErrProtocol) {
		t.Fatal(err)
	}
}
