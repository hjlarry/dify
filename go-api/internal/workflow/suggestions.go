package workflow

import (
	"context"

	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/domain/generation"
)

// Only names the caller can already see may be disclosed to the suggestion
// model. This path deliberately omits document contents and model probes.
func (s *Service) editorDatasets(ctx context.Context, limit int) []string {
	if s.Knowledge == nil {
		return nil
	}
	a, err := s.Knowledge.Console(ctx, "", "", false)
	if err != nil || s.Knowledge.Visibility(ctx, &a, true) != nil {
		return nil
	}
	page, err := s.Knowledge.Store.Datasets(ctx, a, knowledge.DatasetFilter{FilterPage: knowledge.FilterPage{Page: 1, Limit: limit}})
	if err != nil {
		return nil
	}
	var names []string
	for _, v := range page.Data {
		if name, _ := v["name"].(string); name != "" {
			names = append(names, name)
		}
	}
	return names
}

// Suggestions run before a model has been chosen. Failure to propose
// starting points must not prevent the user from opening the editor.
func (s *Service) WorkflowSuggestions(ctx context.Context, sc provider.Scope, mode, language string, count int) []string {
	model, err := s.Providers.Resolve(ctx, sc, provider.Target{Type: "llm"})
	if err != nil || model.Tenant != sc.Tenant || model.Type != "llm" {
		return []string{}
	}
	model.CreatedBy, model.User = "workflow_instruction_suggestions", sc.Account
	datasets := s.editorDatasets(ctx, 10)
	tools := s.Providers.AuthoringTools(ctx, sc.Tenant)
	user := generation.SuggestionPrompt(mode, language, count, datasets, tools)
	text, err := s.editorCompletion(ctx, provider.LLMRequest{Model: model, Parameters: provider.Object{"max_tokens": 512, "temperature": 0.8}}, generation.SuggestionSystem, user)
	if err != nil {
		return []string{}
	}
	return generation.Suggestions(text, count)
}
