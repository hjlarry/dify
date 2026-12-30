package workflow

import (
	"context"
	"errors"

	"github.com/langgenius/dify/go-api/internal/commercial"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/domain/generation"
	"github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

type EditorModel struct {
	Provider, Name, Mode string
	Parameters           provider.Object
}

// Resolve one workspace installation per request. Every stage uses the
// selected model and the normal metered daemon invocation path.
func (s *Service) editorModel(ctx context.Context, sc provider.Scope, cfg EditorModel, app, purpose string) (provider.Model, error) {
	id, err := provider.ParseID(cfg.Provider)
	if err != nil || cfg.Name == "" {
		return provider.Model{}, editorModelError(provider.ErrMissing)
	}
	model, err := s.Providers.Resolve(ctx, sc, provider.Target{Provider: id, Type: "llm", Model: cfg.Name})
	if err != nil {
		return provider.Model{}, editorModelError(err)
	}
	if model.Tenant != sc.Tenant || model.ID != id || model.Name != cfg.Name || model.Type != "llm" {
		return provider.Model{}, provider.ErrPluginIdentity
	}
	model.CreatedBy, model.App, model.User = purpose, app, sc.Account
	return model, nil
}

func editorModelError(err error) error {
	switch {
	case errors.Is(err, commercial.ErrQuotaExceeded):
		return identity.Reject(400, "provider_quota_exceeded", "Your quota for Dify Hosted Model Provider has been exhausted. Please go to Settings -> Model Provider to complete your own provider credentials.")
	case errors.Is(err, provider.ErrMissing), errors.Is(err, provider.ErrCredentialMissing), errors.Is(err, provider.ErrCredentials):
		return identity.Reject(400, "provider_not_initialize", "No valid model provider credentials found. Please go to Settings -> Model Provider to complete your provider credentials.")
	default:
		return err
	}
}

func (s *Service) editorCompletion(ctx context.Context, req provider.LLMRequest, system, user string) (string, error) {
	if system != "" {
		req.Messages = []provider.Object{{"role": "system", "content": system}}
	}
	req.Messages = append(req.Messages, provider.Object{"role": "user", "content": user})
	result, err := provider.Complete(ctx, s.Client, req, nil)
	if err != nil {
		return "", err
	}
	return result.Text, nil
}

// Never interpolate a raw plugin error into a public generation response.
func editorFailure(stage string) string {
	return "Failed to " + stage + ". Error: Completion request failed."
}

func (s *Service) GenerateRule(ctx context.Context, sc provider.Scope, cfg EditorModel, app, task string, noVariables bool) (provider.Object, error) {
	m, err := s.editorModel(ctx, sc, cfg, app, "rule_config")
	if err != nil {
		return nil, err
	}
	req := provider.LLMRequest{Model: m, Parameters: cfg.Parameters}
	result := provider.Object{"prompt": "", "variables": []string{}, "opening_statement": "", "error": ""}
	text, err := s.editorCompletion(ctx, req, "", generation.RulePrompt(task, noVariables))
	if err != nil {
		stage := "generate prefix prompt"
		if noVariables {
			stage = "generate rule config"
		}
		result["error"] = editorFailure(stage)
		return result, ctx.Err()
	}
	result["prompt"] = text
	if noVariables {
		return result, nil
	}
	names, err := s.editorCompletion(ctx, req, "", generation.VariablePrompt(text))
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		result["error"] = editorFailure("generate variables")
	} else {
		result["variables"] = generation.VariableNames(names)
	}
	// A failed extraction still leaves a usable prompt for the opening turn.
	opener, err := s.editorCompletion(ctx, req, "", generation.OpenerPrompt(task, text))
	if err != nil {
		result["error"] = editorFailure("generate conversation opener")
	} else {
		result["opening_statement"] = opener
	}
	return result, ctx.Err()
}

func (s *Service) GenerateCode(ctx context.Context, sc provider.Scope, cfg EditorModel, app, task, language string) (provider.Object, error) {
	m, err := s.editorModel(ctx, sc, cfg, app, "code_generation")
	if err != nil {
		return nil, err
	}
	text, err := s.editorCompletion(ctx, provider.LLMRequest{Model: m, Parameters: cfg.Parameters}, "", generation.CodePrompt(task, language))
	result := provider.Object{"code": text, "language": language, "error": ""}
	if err != nil {
		result["error"] = editorFailure("generate code")
	}
	return result, ctx.Err()
}

func (s *Service) GenerateSchema(ctx context.Context, sc provider.Scope, cfg EditorModel, task string) (provider.Object, error) {
	m, err := s.editorModel(ctx, sc, cfg, "", "structured_output")
	if err != nil {
		return nil, err
	}
	text, err := s.editorCompletion(ctx, provider.LLMRequest{Model: m, Parameters: cfg.Parameters}, generation.SchemaPrompt, task)
	result := provider.Object{"output": "", "error": ""}
	if err != nil {
		result["error"] = editorFailure("generate JSON Schema")
	} else if formatted, ok := generation.StructuredOutput(text); ok {
		result["output"] = formatted
	} else {
		result["error"] = "Failed to generate JSON Schema. Error: Failed to parse structured output from llm: " + text
	}
	return result, ctx.Err()
}

func (s *Service) GenerateWorkflow(ctx context.Context, sc provider.Scope, cfg EditorModel, r generation.Request, onPlan func(provider.Object) error) (generation.Result, error) {
	model, err := s.editorModel(ctx, sc, cfg, "", "workflow_generation")
	if err != nil {
		return generation.Result{}, err
	}
	model.AppType = "unknown"
	switch r.Mode {
	case "workflow":
		model.AppType = "workflow"
	case "advanced-chat":
		model.AppType = "chatflow"
	}
	generator := usecase.Generator{Model: model, Client: s.Client, Parameters: cfg.Parameters, BuilderWorkers: s.BuilderWorkers, Templates: s.ToolSandbox}
	return generator.Generate(ctx, r, cfg.Provider, cfg.Mode, s.Providers.AuthoringTools(ctx, sc.Tenant), onPlan)
}
