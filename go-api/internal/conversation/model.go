package conversation

import (
	"context"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

type generation struct {
	domain.Direct
	model  provider.Model
	mode   string
	schema provider.Object
}

func (s *Service) bind(ctx context.Context, d domain.Direct) (generation, error) {
	g := generation{Direct: d}
	scope := provider.Scope{Tenant: d.Tenant}
	if d.Role == "account" {
		scope.Account = d.User
	}
	model, err := s.Workflows.Providers.Resolve(ctx, scope, d.Target)
	if err != nil {
		return g, err
	}
	if model.Tenant != d.Tenant || model.ID != d.Target.Provider || model.Type != "llm" || model.Name != d.Model {
		return g, provider.ErrPluginIdentity
	}
	model.App, model.Conversation, model.Message, model.User = d.App, d.Conversation, d.Message, d.User
	model.CreatedBy, model.AppType = "app", d.Mode
	if d.Mode == "agent-chat" {
		model.AppType = "agent"
	}
	g.model = model
	g.schema, err = s.Workflows.Client.Schema(ctx, model)
	if err != nil {
		return g, err
	}
	g.mode = d.Config.Model.Mode
	if g.mode == "" {
		props, _ := g.schema["model_properties"].(provider.Object)
		g.mode = "chat"
		if props["mode"] == "completion" {
			g.mode = "completion"
		}
	}
	return g, nil
}

func (s *Service) memory(ctx context.Context, g generation, media *nodes.PromptMedia, req provider.LLMRequest) ([]provider.Object, error) {
	if g.Fresh {
		return nil, nil
	}
	if g.mode == "chat" && g.Query != "" && len(req.Messages) > 0 {
		req.Messages = req.Messages[:len(req.Messages)-1]
	}
	client := s.Workflows.Client
	budget, err := provider.HistoryBudget(ctx, client, req, g.schema)
	if err != nil {
		return nil, err
	}
	owner := g.Owner()
	turns, err := s.Workflows.History(ctx, owner, g.Message, 500, s.Workflows.InputFiles(owner))
	if err != nil {
		return nil, err
	}
	history, err := promptTurns(ctx, turns, media, g.Config.Upload.Image.Detail)
	if err != nil {
		return nil, err
	}
	skip, err := provider.HistoryOffset(ctx, client, g.model, history, budget)
	if err != nil {
		return nil, err
	}
	return history[skip:], nil
}

func promptTurns(ctx context.Context, turns []nodes.Turn, media *nodes.PromptMedia, detail string) ([]provider.Object, error) {

	history := make([]provider.Object, 0, len(turns)*2)
	for _, turn := range turns {
		user, err := media.Content(ctx, turn.User, turn.Files, detail)
		if err != nil {
			return nil, err
		}
		assistant, err := media.Content(ctx, turn.Assistant, turn.AssistantFiles, detail)
		if err != nil {
			return nil, err
		}
		history = append(history, provider.Object{"role": "user", "content": user}, provider.Object{"role": "assistant", "content": assistant})
	}
	return history, nil
}

func (s *Service) prompt(ctx context.Context, g generation, retrieved *knowledge.Result, stream bool) (provider.LLMRequest, error) {
	var contextText *string
	if retrieved != nil {
		contextText = &retrieved.Context
	}
	if !g.Config.Upload.Image.Enabled || g.Config.PromptType == "advanced" {
		retrieved = nil
	}
	req, err := g.Compose(g.mode, contextText, nil)
	if err != nil {
		return req, err
	}
	req.Model = g.model
	media, attachments, err := s.Workflows.PromptMedia(ctx, g.Owner(), retrieved)
	if err != nil {
		return req, err
	}
	history, err := s.memory(ctx, g, &media, req)
	if err != nil {
		return req, err
	}
	if history != nil {
		req, err = g.Compose(g.mode, contextText, history)
		if err != nil {
			return req, err
		}
	}
	req.Model, req.Stream = g.model, stream
	files := append(g.Files, attachments...)
	if len(files) > 0 {
		if n := len(req.Messages); n == 0 || req.Messages[n-1]["role"] != "user" {
			req.Messages = append(req.Messages, provider.Object{"role": "user", "content": ""})
		}
		last := req.Messages[len(req.Messages)-1]
		text, _ := last["content"].(string)
		last["content"], err = media.Content(ctx, text, files, g.Config.Upload.Image.Detail)
		if err != nil {
			return req, err
		}
	}
	if len(req.Messages) == 0 {
		return req, domain.ErrConfig
	}
	err = provider.FitOutput(ctx, s.Workflows.Client, &req, g.schema)
	return req, err
}
