package domain

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestModelChunkParts(t *testing.T) {
	var chunk Chunk
	raw := `{"model":"fixture","reasoning_content":"A","delta":{"index":0,"reasoningContent":"B","message":{"reasoning":"C","content":"answer"}}}`
	if err := json.Unmarshal([]byte(raw), &chunk); err != nil || chunk.Text() != "answer" || !slices.Equal(chunk.ReasoningParts(), []string{"A", "B", "C"}) {
		t.Fatal(chunk, err)
	}
	var second Chunk
	if err := json.Unmarshal([]byte(`{"reasoning":{"opaque":1},"delta":{"message":{"content":"plain"}}}`), &second); err != nil || len(second.ReasoningParts()) != 0 || second.Text() != "plain" {
		t.Fatal(second, err)
	}
}
