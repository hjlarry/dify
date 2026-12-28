package nodes_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

func TestAgentFunctionVisibility(t *testing.T) {
	type obj = engine.Fields
	spec := nodes.ToolSpec{ID: "demo", Provider: "builtin", Name: "find", Params: obj{"secret": "sealed", "tenant": "fixed"}}
	var got obj
	b := nodes.ToolBinding{
		Parameters: map[string]nodes.ToolParameter{"q": {Type: "string", Required: true}, "tags": {Type: "select", Multiple: true}, "secret": {Type: "secret-input"}, "tenant": {Type: "string"}, "attachment": {Type: "files"}},
		Declaration: obj{"credentials": "never", "description": obj{"llm": "Search for text"}, "parameters": []any{
			obj{"name": "q", "form": "llm", "llm_description": "Query text"}, obj{"name": "tags", "form": "llm", "multiple": true, "options": []any{obj{"value": "abc"}}},
			obj{"name": "secret", "form": "form"}, obj{"name": "tenant", "form": "form"}, obj{"name": "attachment", "form": "llm"},
		}},
		Invoke: func(_ context.Context, args obj, _ func(provider.ToolMessage) error) (engine.Usage, error) {
			got = args
			return engine.Usage{}, nil
		},
	}
	ctx := t.Context()
	decrypt := func(_ context.Context, token string) (string, error) {
		if token != "sealed" {
			t.Fatal(token)
		}
		return "clear", nil
	}
	f, err := nodes.BindAgentFunction(ctx, spec, b, decrypt)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"never", "secret", "sealed", "clear", "tenant", "attachment"} {
		if strings.Contains(string(raw), key) {
			t.Fatal(string(raw))
		}
	}
	for _, part := range []string{"Search for text", "Query text", `"required":["q"]`, `"enum":["abc"]`} {
		if !strings.Contains(string(raw), part) {
			t.Fatal(string(raw))
		}
	}
	emit := func(provider.ToolMessage) error { return nil }
	for _, v := range []any{obj{}, obj{"q": "normal", "tenant": "override"}, obj{"secret": "bad", "q": "bad"}, "text"} {
		if _, err = f.Invoke(ctx, v, emit); !errors.Is(err, provider.ErrInvalid) || got != nil {
			t.Fatal(err)
		}
	}
	if _, err = f.Invoke(ctx, obj{"q": "hello", "tags": "abc"}, emit); err != nil || got["tenant"] != "fixed" || got["secret"] != "clear" || got["tags"].([]any)[0] != "abc" {
		t.Fatal(err)
	}
	b.Parameters["attachment"] = nodes.ToolParameter{Type: "files", Required: true}
	if _, err = nodes.BindAgentFunction(ctx, spec, b, decrypt); !errors.Is(err, provider.ErrInvalid) {
		t.Fatal(err)
	}
}
