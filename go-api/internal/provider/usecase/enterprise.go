package usecase

import (
	"context"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

func (s *Service) ActivateForEnterprise(ctx context.Context, tenant, provider, credential string, target domain.Target) error {
	id, err := domain.ParseID(provider)
	if err != nil {
		return domain.ErrMissing
	}
	providers, err := s.Daemon.Providers(ctx, tenant)
	if err != nil {
		return err
	}
	p, err := domain.Find(providers, id)
	if err != nil {
		return err
	}
	target.Provider = p.ID
	return s.Store.ActivateForEnterprise(ctx, tenant, target, credential)
}
