package workflow

import (
	"context"
	"strings"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/adapter"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

// InvokePluginModel turns a blocking result into one delta. Structured
// streams carry a separate terminal delta after all model text has arrived.
func (s *Service) InvokePluginModel(ctx context.Context, req provider.LLMRequest, schema provider.Object, emit func(provider.Chunk) error) error {
	if schema != nil {
		declaration, err := s.Client.Schema(ctx, req.Model)
		if err != nil {
			return err
		}
		if err = nodes.PrepareStructuredOutput(&req, declaration, schema); err != nil {
			return err
		}
	}
	final := provider.Chunk{Model: req.Name}
	final.Delta.Index = new(int)
	var text string
	if req.Stream {
		if schema == nil {
			return s.Client.InvokeLLM(ctx, req, emit)
		}
		var buf strings.Builder
		err := s.Client.InvokeLLM(ctx, req, func(c provider.Chunk) error {
			buf.WriteString(c.Text())
			c.Model, c.Structured = req.Name, nil
			final.Fingerprint = c.Fingerprint
			return emit(c)
		})
		if err != nil {
			return err
		}
		text = buf.String()
		final.Delta.Message = provider.Object{"role": "assistant", "content": ""}
	} else {
		result, err := provider.Complete(ctx, s.Client, req, nil)
		if err != nil {
			return err
		}
		final.Fingerprint = result.Fingerprint
		final.Delta.Message = result.Assistant()
		final.Delta.Usage = result.Usage
		if schema != nil {
			var ok bool
			if text, ok = final.Delta.Message["content"].(string); !ok {
				return provider.ErrProtocol
			}
		}
	}
	if schema != nil {
		final.Structured = nodes.StructuredAnswer(text)
		if final.Structured == nil {
			return provider.ErrProtocol
		}
	}
	return emit(final)
}

func (s *Service) PluginSummary(ctx context.Context, scope provider.Scope, text, instruction string) (string, error) {
	t := adapter.ToolProviders{Models: s.Client, Store: s.Providers.Store, Resolver: s.Providers}
	return t.PluginSummary(ctx, scope, text, instruction)
}
