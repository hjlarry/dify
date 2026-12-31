package errtext

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"
)

func TestMessage(t *testing.T) {
	const text = "Operation 2: Invalid value."
	first := New(text)
	second := Errorf("Operation %d: %s.", 2, "Invalid value")
	if first.Error() != text || second.Error() != text || errors.Is(first, second) || errors.Is(first, New(text)) {
		t.Fatal("changed text or conflated distinct sentinels")
	}
	wrapped := fmt.Errorf("owner: %w", first)
	var m *Message
	if !errors.Is(wrapped, first) || !errors.As(wrapped, &m) || m.Error() != text {
		t.Fatal("message was lost through wrapping")
	}
	if raw, err := json.Marshal(map[string]error{"error": first}); err != nil || string(raw) != `{"error":{}}` {
		t.Fatal("implicitly exposed the message", err)
	}
}
