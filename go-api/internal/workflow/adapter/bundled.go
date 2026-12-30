package adapter

import (
	"context"
	"errors"
	"time"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
	"github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

func (t ToolProviders) bundled(ctx context.Context, spec nodes.ToolSpec, local provider.ToolProvider) (nodes.ToolBinding, error) {
	var empty nodes.ToolBinding
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if !t.Builtin.Owner.CanInvokeTool(t.Builtin.Message) || spec.Source != "" && spec.Source != "workspace" || spec.Credential != "" {
		return empty, provider.ErrInvalid
	}
	declaration, err := local.Tool(spec.Name)
	if err != nil {
		return empty, err
	}
	var dynamic []provider.Object
	if spec.ID == "audio" {
		dynamic = audioFields(spec)
	}
	binding, err := usecase.DeclaredTool(declaration, dynamic)
	if err != nil {
		return empty, err
	}
	binding.Invoke = func(ctx context.Context, args engine.Fields, emit func(provider.ToolMessage) error) (engine.Usage, error) {
		var usage engine.Usage
		if err := ctx.Err(); err != nil {
			return usage, err
		}
		switch spec.ID {
		case "audio":
			return usage, t.audio(ctx, spec.Name, args, emit)
		case "webscraper":
			return t.webTool(ctx, webReaderClient, args, emit)
		case "code":
			language, _ := args["language"].(string)
			code, _ := args["code"].(string)
			stdout, err := t.Sandbox.script(ctx, language, code)
			if err != nil {
				var node *engine.NodeError
				if errors.As(err, &node) {
					return usage, &engine.NodeError{Type: "ToolInvokeError", Message: node.Message, Uncertain: node.Uncertain}
				}
				return usage, err
			}
			return usage, emit(toolText(stdout))
		case "time":
			text, err := timeTool(spec.Name, args, time.Now())
			if err != nil {
				return usage, &engine.NodeError{Type: "ToolInvokeError", Message: err.Error()}
			}
			return usage, emit(toolText(text))
		default:
			return usage, provider.ErrMissing
		}
	}
	return binding, nil
}

func toolText(text string) provider.ToolMessage {
	return provider.ToolMessage{Type: "text", Message: provider.Object{"text": text}}
}
