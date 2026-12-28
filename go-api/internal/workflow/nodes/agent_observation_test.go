package nodes

import (
	"context"
	"errors"
	"testing"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func TestAgentObservation(t *testing.T) {
	files := &memoryFiles{}
	rt := ToolRuntime{Files: files}
	messages := []provider.ToolMessage{
		{Type: "json", Message: engine.Fields{"json_object": engine.Fields{"answer": "中文"}}},
		{Type: "text", Message: engine.Fields{"text": `{"b": 2,"a": 1}`}},
		{Type: "json", Message: engine.Fields{"json_object": engine.Fields{"a": 1, "b": 2}}},
		{Type: "variable", Message: engine.Fields{"variable_name": "raw", "variable_value": "private"}},
		{Type: "link", Message: engine.Fields{"text": "https://example.com"}},
		{Type: "json", Message: engine.Fields{"json_object": []any{true, nil}}},
		{Type: "json", Message: engine.Fields{"json_object": []any{true, nil}}},
		{Type: "json", Message: engine.Fields{"suppress_output": true, "json_object": engine.Fields{"internal": true}}},
		{Type: "blob", Message: engine.Fields{"blob": []byte("hello")}, Meta: engine.Fields{"mimetype": "text/plain", "filename": "dir/file.txt"}},
	}
	fn := AgentFunction{Invoke: func(_ context.Context, in any, emit func(provider.ToolMessage) error) (engine.Usage, error) {
		if in != "in" {
			t.Fatal(in)
		}
		for _, m := range messages {
			if err := emit(m); err != nil {
				return engine.Usage{}, err
			}
		}
		return engine.Usage{Total: 7}, nil
	}}
	obs, err := rt.InvokeFunction(t.Context(), fn, "in")
	if err != nil || obs.Text != `{"b": 2,"a": 1}result link: https://example.com. please tell user to check it.text='/files/tools/saved.bin'{"answer": "中文"}[true, null][true, null]` || obs.Usage.Total != 7 || len(obs.Files) != 1 || files.stored != "file.txt text/plain hello" {
		t.Fatal(obs, err, files)
	}
	messages = append(messages, provider.ToolMessage{Type: "blob_chunk"})
	obs, err = rt.InvokeFunction(t.Context(), fn, "in")
	if !errors.Is(err, provider.ErrProtocol) || obs.Text != "" || len(obs.Files) != 0 {
		t.Fatal(obs, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := rt.InvokeFunction(ctx, fn, "in"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
