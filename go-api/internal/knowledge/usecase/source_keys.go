package usecase

import (
	"context"
	"encoding/json"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

type SourceKeys interface {
	SourceKeys(context.Context, string) ([]domain.Object, error)
	AddSourceKey(context.Context, string, string, string, string) error
	DeleteSourceKey(context.Context, string, string) error
}

func (s *Service) BindSourceKey(ctx context.Context, a domain.Scope, in domain.SourceKeyInput) error {
	web, err := in.Access()
	if err != nil {
		return err
	}
	if s.Vault == nil || s.ValidateSourceKey == nil {
		return domain.ErrBindingDown
	}
	if err = s.ValidateSourceKey(ctx, web); err != nil {
		return err
	}
	raw, err := s.Vault.Encrypt(ctx, a.Tenant, in.Credentials.Config, []string{"api_key"})
	if err != nil {
		return err
	}
	sealed, err := json.Marshal(domain.Object{"auth_type": in.Credentials.Kind, "config": json.RawMessage(raw)})
	if err != nil {
		return err
	}
	return s.Store.AddSourceKey(ctx, a.Tenant, in.Category, in.Provider, string(sealed))
}
