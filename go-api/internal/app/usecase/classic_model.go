package usecase

import (
	"context"
	"errors"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

func (s *Service) SaveClassicModel(ctx context.Context, sc domain.Scope, base domain.ClassicRevision, body map[string]any) error {
	cfg, err := domain.ParseClassicModel(body)
	if err != nil {
		return err
	}
	if s.Classic == nil {
		return provider.ErrCredentials
	}
	name, model := cfg.Selection()
	id, err := provider.ParseID(name)
	if err != nil {
		return domain.Invalid("Invalid model provider.")
	}
	mode, err := s.Classic.LLMMode(ctx, provider.Scope{Tenant: sc.Tenant, Account: sc.Account}, provider.Target{Provider: id, Type: "llm", Model: model})
	if errors.Is(err, provider.ErrMissing) || errors.Is(err, provider.ErrInvalid) {
		return domain.Invalid("model.name must be in the specified model list")
	}
	if err != nil {
		return err
	}
	if err = cfg.Normalize(base.Mode, id.String(), mode); err != nil {
		return err
	}
	agent, _ := cfg["agent_mode"].(map[string]any)
	if err = s.SealClassicTools(ctx, sc, base.Agent, agent); err != nil {
		return err
	}
	return s.Apps.SaveClassicRevision(ctx, sc, base, cfg)
}
