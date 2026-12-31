package conversation

import (
	"context"
	"time"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/conversation/usecase"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

func (s *Service) SuggestedQuestions(ctx context.Context, c domain.Caller, message string) ([]string, error) {
	empty := []string{}
	settings, err := s.Store.Suggestions(ctx, c, message)
	if err != nil {
		return nil, err
	}
	if settings.Config == nil {
		return empty, nil
	}
	if settings.Config["enabled"] != true {
		reason := "The 'Suggested Questions After Answer' feature is disabled."
		if c.Role == "account" {
			reason = "Function Suggested questions after answer disabled."
		} else if c.Origin == "web-app" {
			reason += " Please refresh your page."
		}
		return nil, identity.Reject(403, "app_suggested_questions_after_answer_disabled", reason)
	}
	scope := provider.Scope{Tenant: c.Tenant}
	if c.Role == "account" {
		scope.Account = c.User
	}
	if s.Workflows.Providers == nil || s.Workflows.Client == nil {
		return empty, nil
	}
	model, err := s.Workflows.Providers.Resolve(ctx, scope, provider.Target{Type: "llm"})
	if err != nil {
		return empty, nil
	}
	if model.Tenant != c.Tenant || model.Type != "llm" {
		return nil, provider.ErrPluginIdentity
	}
	stamp := func(m *provider.Model) {
		m.App, m.Conversation, m.Message, m.User = c.App, settings.Conversation, message, c.User
		m.CreatedBy, m.AppType = "app", c.Mode
	}
	stamp(&model)
	t := domain.Turn{Caller: c, Message: settings.Latest, Conversation: settings.Conversation}
	owner := t.Owner()
	turns, err := s.Workflows.AnswerHistory(ctx, owner, t.Message)
	if err != nil {
		return nil, err
	}
	media, _, err := s.Workflows.PromptMedia(ctx, owner, nil)
	if err != nil {
		return nil, err
	}
	history, err := promptTurns(ctx, turns, &media, "high")
	if err != nil {
		return nil, err
	}
	client := s.Workflows.Client
	skip, err := provider.HistoryOffset(ctx, client, model, history, 3000)
	if err != nil {
		return nil, usecase.DirectFailure(err)
	}
	start := time.Now()
	req := provider.LLMRequest{Model: model, Messages: []provider.Object{{"role": "user", "content": domain.SuggestionPrompt(history[skip:], settings.Config)}}}
	cfg, _ := settings.Config["model"].(provider.Object)
	key, _ := cfg["provider"].(string)
	name, _ := cfg["name"].(string)
	if id, e := provider.ParseID(key); e == nil && name != "" {
		target := provider.Target{Provider: id, Type: "llm", Model: name}
		if selected, e := s.Workflows.Providers.Resolve(ctx, scope, target); e == nil {
			if selected.Tenant != c.Tenant || selected.ID != id || selected.Name != name || selected.Type != "llm" {
				return nil, provider.ErrPluginIdentity
			}
			stamp(&selected)
			req.Model = selected
			req.Parameters, req.Stop = domain.SuggestionParams(cfg)
		}
	}
	if req.Parameters == nil {
		schema, _ := client.Schema(ctx, model)
		req.Parameters = domain.SuggestionDefaults(schema)
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	result, err := provider.Complete(ctx, client, req, nil)
	questions := empty
	if err == nil {
		questions = domain.SuggestionList(result.Text)
	}
	// The prompt can use the latest message, but the question request belongs to the selected message.
	op := messageOperation(&t, start)
	op.Message = message
	s.Workflows.Telemetry.Activity(ctx, "suggested_question", op)
	s.Store.Events.Suggestions(ctx, messageScope(c), message, questions, time.Since(start).Seconds())
	return questions, nil
}
