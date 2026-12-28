package nodes

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

// The host binds credentials and conversation history to the run identity.
// Neither is accepted from node JSON or looked up by a user-supplied tenant.
type ModelRuntime struct {
	Resolve         func(context.Context, provider.Target) (provider.Model, error)
	Client          ModelClient
	History         func(context.Context, provider.Model, int) ([]Turn, error)
	Attachments     func(context.Context, string) ([]engine.File, error)
	AttachmentFiles FileAccess
	Files           FileAccess
	Renderer        Renderer
}

type ModelClient interface {
	provider.TokenCounter
	provider.LanguageModel
	Schema(context.Context, provider.Model) (provider.Object, error)
}
type Turn struct {
	ID, User, Assistant   string
	Files, AssistantFiles []engine.File
}
type modelConfig struct {
	Provider, Name, Mode string
	Params               engine.Fields `json:"completion_params"`
}

type modelSchema struct {
	Features []string
	Rules    []struct {
		Name    string
		Options []any
	} `json:"parameter_rules"`
}

func (s modelSchema) supports(feature string) bool {
	if feature == "structured-output" && s.Features == nil {
		for _, r := range s.Rules {
			if r.Name == "json_schema" {
				return true
			}
		}
	}
	return slices.Contains(s.Features, feature)
}

func (s modelSchema) allows(param, value string) bool {
	for _, r := range s.Rules {
		if r.Name != param {
			continue
		}
		for _, opt := range r.Options {
			if opt == value {
				return true
			}
		}
	}
	return false
}

type modelCall struct {
	req         provider.LLMRequest
	mode        string
	schema      modelSchema
	declaration engine.Fields
	runtime     ModelRuntime
	inputs      engine.Fields
	// Prompt log entries never contain file bytes or unmasked variables.
	sources []engine.Fields
	prompts []engine.Fields
	bytes   int64
}

const maxModelFileBytes = 32 << 20

func (rt ModelRuntime) prepare(ctx context.Context, in engine.Invocation, c modelConfig) (*modelCall, error) {
	id, err := provider.ParseID(c.Provider)
	target := provider.Target{Provider: id, Model: c.Name, Type: "llm"}
	if err != nil || !target.Valid() || rt.Resolve == nil || rt.Client == nil {
		return nil, &engine.NodeError{Type: "ModelNotExistError", Message: "Model is not available"}
	}
	if c.Mode != "chat" && c.Mode != "completion" {
		return nil, &engine.NodeError{Type: "LLMModeRequiredError", Message: "Invalid model mode"}
	}
	model, err := rt.Resolve(ctx, target)
	if err != nil {
		return nil, err
	}
	if model.ID != id || model.Name != c.Name || model.Type != "llm" {
		return nil, provider.ErrPluginIdentity
	}
	raw, err := rt.Client.Schema(ctx, model)
	if err != nil {
		return nil, err
	}
	schema, err := json.Marshal(raw)
	if err != nil || raw == nil {
		return nil, provider.ErrProtocol
	}
	call := &modelCall{
		runtime: rt, mode: c.Mode, declaration: raw,
		req:    provider.LLMRequest{Model: model, Parameters: engine.Fields{}, Stream: true},
		inputs: engine.Fields{"model_provider": id.String(), "model_name": model.Name},
	}
	if err = json.Unmarshal(schema, &call.schema); err != nil {
		return nil, provider.ErrProtocol
	}
	for k, v := range c.Params {
		if k == "stop" {
			if v == nil {
				continue
			}
			data, err := json.Marshal(v)
			if err != nil || json.Unmarshal(data, &call.req.Stop) != nil {
				return nil, errors.New("invalid model stop sequence")
			}
			continue
		}
		if s, ok := v.(string); ok && strings.Contains(s, "{{#") {
			s = in.Variables.Render(s).Text()
			if utf8.RuneCountInString(s) > 1024 {
				s = string([]rune(s)[:1024])
			}
			var scalar any
			v = s
			if json.Unmarshal([]byte(s), &scalar) == nil {
				switch scalar.(type) {
				case bool, float64:
					v = scalar
				}
			}
		}
		call.req.Parameters[k] = v
	}
	return call, nil
}

func (c *modelCall) message(role string, content, log any) {
	c.req.Messages = append(c.req.Messages, engine.Fields{"role": role, "content": content})
	c.prompts = append(c.prompts, engine.Fields{"role": role, "text": log})
}

func (c *modelCall) text(role, text, log string) {
	if text != "" {
		c.message(role, text, log)
	}
}

func (c *modelCall) invoke(ctx context.Context, out *engine.Result, consume func(provider.Chunk) error) (provider.ModelResult, error) {
	if len(c.req.Messages) == 0 {
		return provider.ModelResult{}, &engine.NodeError{Type: "NoPromptFoundError", Message: "No prompt found in the LLM configuration. Please ensure a prompt is properly configured before proceeding."}
	}
	out.Process = engine.Fields{"model_mode": c.mode, "prompts": c.prompts, "model_provider": c.req.ID.String(), "model_name": c.req.Name}
	seen := false
	// The last usage delta is the cumulative bill. Preserve it even when
	// schema validation, file persistence or the consumer subsequently fails.
	result, err := provider.Complete(ctx, c.runtime.Client, c.req, func(chunk provider.Chunk) error {
		seen = true
		if u := chunk.Delta.Usage; u != nil {
			b, err := json.Marshal(u)
			var usage engine.Usage
			if err != nil || json.Unmarshal(b, &usage) != nil || usage.Prompt < 0 || usage.Completion < 0 || usage.Total < 0 {
				return provider.ErrProtocol
			}
			out.Usage = usage
			out.Process["usage"] = maps.Clone(u)
		}
		if chunk.Delta.FinishReason != "" {
			out.Process["finish_reason"] = chunk.Delta.FinishReason
		}
		if consume != nil {
			return consume(chunk)
		}
		return nil
	})
	if errors.Is(err, provider.ErrSettlement) {
		return provider.ModelResult{}, &engine.NodeError{Type: "ModelQuotaError", Message: provider.ErrSettlement.Error(), Uncertain: true}
	}
	if err != nil {
		return provider.ModelResult{}, err
	}
	if !seen {
		return provider.ModelResult{}, provider.ErrProtocol
	}
	if result.Usage == nil {
		result.Usage = engine.Fields{"prompt_tokens": 0, "completion_tokens": 0, "total_tokens": 0}
		out.Process["usage"] = result.Usage
	}
	return result, nil
}
