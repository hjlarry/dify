package nodes_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

func TestNativeToolDeclaration(t *testing.T) {
	type obj = engine.Fields
	max := 2
	op := domain.AgentTool{Provider: "builtin", ID: "demo", Name: "lookup", Maximum: &max, Parameters: obj{"fixed": "constant", "password": "encrypted"}}
	var got obj
	binding := nodes.ToolBinding{
		Parameters: map[string]nodes.ToolParameter{"input": {Type: "file", Required: true}, "fixed": {Type: "string"}, "password": {Type: "secret-input"}, "count": {Type: "integer", Default: 2}},
		Declaration: obj{"identity": obj{"label": obj{"en_US": "Find"}}, "credentials": "never", "parameters": []any{
			obj{"name": "input", "form": "llm", "credentials": "never"},
			obj{"name": "fixed", "form": "llm"},
			obj{"name": "password", "form": "form"},
		}},
		Invoke: func(_ context.Context, params obj, _ func(provider.ToolMessage) error) (engine.Usage, error) {
			got = params
			return engine.Usage{}, nil
		},
	}
	ctx := t.Context()
	decrypt := func(_ context.Context, v string) (string, error) { return "cleartext", nil }
	tool, err := nodes.PrepareNativeTool(ctx, op, binding, decrypt)
	if err != nil || tool.Plugin || tool.Config["provider_id"] != "demo" || tool.Config["max_calls_per_run"] != 2 || tool.Labels["en_US"] != "Find" {
		t.Fatal(err)
	}
	config, _ := json.Marshal(tool.Config)
	if strings.Contains(string(config), "cleartext") || strings.Contains(string(config), "never") || strings.Contains(string(config), "encrypted") {
		t.Fatal("private data exposed")
	}
	schema, _ := json.Marshal(tool.Config["parameters_json_schema"])
	if !strings.Contains(string(schema), "transfer_method") || strings.Contains(string(schema), "fixed") || strings.Contains(string(schema), "password") {
		t.Fatal(string(schema))
	}
	ref := engine.FileReference("account-file")
	fn := tool.Function(nodes.ToolRuntime{ResolveFile: func(_ context.Context, v obj) (engine.File, error) {
		if v["reference"] != ref || len(v) != 2 {
			t.Fatal(v)
		}
		return engine.File{Reference: ref, TransferMethod: "local_file", Type: "image"}, nil
	}})
	emit := func(provider.ToolMessage) error { return nil }
	input := obj{"transfer_method": "local_file", "reference": ref, "upload_file_id": "other"}
	for _, bad := range []obj{{}, {"input": "/path"}, {"input": obj{"transfer_method": "tool_file", "reference": "id"}}, {"input": input, "password": "bad"}, {"input": input, "fixed": "bad"}} {
		if _, err = fn.Invoke(ctx, bad, emit); !errors.Is(err, provider.ErrInvalid) || got != nil {
			t.Fatal(err)
		}
	}
	if _, err = fn.Invoke(ctx, obj{"input": input}, emit); err != nil || got["password"] != "cleartext" || got["fixed"] != "constant" || got["input"].(engine.File).Reference != ref || got["count"] == nil {
		t.Fatal(err)
	}
	op.ID, op.Provider, op.Kind = "acme/demo/demo", "plugin", "api-key"
	id, _ := provider.ToolID(op.ID)
	binding.Plugin = &provider.Dispatch{ID: id, Identifier: "acme/demo:1.0@sha", Credentials: provider.Credentials{"key": "private"}, CredentialType: "api-key"}
	tool, err = nodes.PrepareNativeTool(ctx, op, binding, decrypt)
	if err != nil || !tool.Plugin || tool.Config["plugin_id"] != "acme/demo" || tool.Config["plugin_unique_identifier"] != binding.Plugin.Identifier {
		t.Fatal(err)
	}
	binding.Plugin.CredentialID = "selected"
	grant := tool.Grant(op)
	data, err := json.Marshal(grant)
	if err != nil || grant["credential_id"] != "selected" || grant["plugin_installation"] != binding.Plugin.Identifier || strings.Contains(string(data), "private") || strings.Contains(string(data), "cleartext") || !strings.Contains(string(data), "encrypted") {
		t.Fatal("tool authority did not preserve only credential references")
	}
	raw, _ := json.Marshal(tool)
	if strings.Contains(string(raw), "private") || strings.Contains(string(raw), "cleartext") {
		t.Fatal("exported credential")
	}
	binding.Plugin.Identifier = "other/demo:1.0"
	if _, err = nodes.PrepareNativeTool(ctx, op, binding, decrypt); !errors.Is(err, provider.ErrCredentials) {
		t.Fatal(err)
	}
}
