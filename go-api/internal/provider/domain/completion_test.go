package domain

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

type responses []Object

func (s responses) InvokeLLM(_ context.Context, _ LLMRequest, emit func(Chunk) error) error {
	for _, msg := range s {
		var c Chunk
		c.Delta.Message = msg
		if err := emit(c); err != nil {
			return err
		}
	}
	return nil
}

func TestAssistantContinuation(t *testing.T) {
	call := func(id, name, args string) Object {
		return Object{"tool_calls": []any{Object{"id": id, "function": Object{"name": name, "arguments": args}}}}
	}
	// Graphon 0.10.0 merge_tool_call_deltas keeps first-seen order, even
	// when an older ID is updated before an unnamed suffix.
	chunks := responses{
		{"content": "开头", "opaque_body": "old"},
		call("a", "find", "old"), call("b", "read", "{"), call("a", "find", `{"q":`), call("", "", "}"), call("a", "", "1}"),
		{"content": []any{Object{"type": "text", "data": "中间"}}, "opaque_body": "continuation"},
		{"content": "结尾"},
	}
	result, err := Complete(t.Context(), chunks, LLMRequest{}, nil)
	if err != nil || result.Text != "开头中间结尾" || len(result.ToolCalls) != 2 {
		t.Fatal(result, err)
	}
	for i, want := range []string{`{"q":1}`, "{}"} {
		if result.ToolCalls[i]["function"].(Object)["arguments"] != want {
			t.Fatal(result.ToolCalls)
		}
	}
	msg := result.Assistant()
	if msg["opaque_body"] != "continuation" || len(msg["content"].([]any)) != 3 || msg["role"] != "assistant" {
		t.Fatal(msg)
	}
	raw, _ := json.Marshal(result)
	if strings.Contains(string(raw), "continuation") {
		t.Fatal(string(raw))
	}
	if _, err = Complete(t.Context(), responses{call("", "", "orphan")}, LLMRequest{}, nil); !errors.Is(err, ErrProtocol) {
		t.Fatal(err)
	}
	result, err = Complete(t.Context(), responses{call("", "find", "{}"), call("", "find", "{}")}, LLMRequest{}, nil)
	if err != nil || len(result.ToolCalls) != 2 || result.ToolCalls[0]["id"] == result.ToolCalls[1]["id"] || result.Assistant()["content"] != "" {
		t.Fatal(result, err)
	}
}
