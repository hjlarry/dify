package usecase

import (
	"context"
	"errors"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/commercial"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

func (s *Service) SaveClassicModel(ctx context.Context, sc domain.Scope, base domain.ClassicRevision, body map[string]any) error {
	cfg, err := s.PrepareClassicModel(ctx, sc, base, body)
	if err != nil {
		return err
	}
	return s.Apps.SaveClassicRevision(ctx, sc, base, cfg)
}

// PrepareClassicModel is also used for Console debugger overrides. Secrets
// must be sealed before the configuration can be attached to a message.
func (s *Service) PrepareClassicModel(ctx context.Context, sc domain.Scope, base domain.ClassicRevision, body map[string]any) (domain.ClassicModel, error) {
	cfg, err := domain.ParseClassicModel(body)
	if err != nil {
		return nil, err
	}
	if s.Classic == nil {
		return nil, provider.ErrCredentials
	}
	name, model := cfg.Selection()
	id, err := provider.ParseID(name)
	if err != nil {
		return nil, domain.Invalid("Invalid model provider.")
	}
	mode, err := s.Classic.LLMMode(ctx, provider.Scope{Tenant: sc.Tenant, Account: sc.Account}, provider.Target{Provider: id, Type: "llm", Model: model})
	if errors.Is(err, provider.ErrMissing) || errors.Is(err, provider.ErrInvalid) {
		return nil, domain.Invalid("model.name must be in the specified model list")
	}
	if err != nil {
		return nil, err
	}
	if err = cfg.Normalize(base.Mode, id.String(), mode); err != nil {
		return nil, err
	}
	agent, _ := cfg["agent_mode"].(map[string]any)
	if err = s.SealClassicTools(ctx, sc, base.Agent, agent); err != nil {
		return nil, err
	}
	return cfg, nil
}

func (s *Service) ConvertChat(ctx context.Context, sc domain.Scope, input domain.ChatConversion) (domain.View, error) {
	sub, ok := identity.Console(ctx)
	if !ok || sub.ID != sc.Tenant || sub.AccountID != sc.Account {
		return nil, domain.ErrForbidden
	}
	if err := s.CheckCreation(ctx, sc.Tenant); err != nil {
		return nil, err
	}
	input.HoldAccess = s.Auth.Config.Edition == "ENTERPRISE"
	out, err := s.Apps.ConvertChat(ctx, sc, input)
	if errors.Is(err, domain.ErrMissing) {
		return nil, domain.ErrConsoleApp
	}
	if err != nil {
		return nil, err
	}
	target := sc
	target.App = out.ID
	if input.HoldAccess {
		if err = s.initializeWebAccess(ctx, target, "advanced-chat", sc.App, out.APIEnabled, out.SiteEnabled); err != nil {
			return nil, err
		}
	}
	if s.Auth.Config.RBACEnabled {
		s.bindAppCreator(ctx, target, out.ID)
	}
	if s.Auth.Config.BillingEnabled {
		if err = s.Auth.Sessions.InvalidateBilling(ctx, sc.Tenant); err != nil {
			return nil, err
		}
	}
	perms, err := s.Auth.Permissions(ctx, sub, commercial.Resources{App: out.ID})
	if err != nil {
		return nil, err
	}
	return domain.View{"new_app_id": out.ID, "permission_keys": append([]string{}, perms.App.For(out.ID)...)}, nil
}
