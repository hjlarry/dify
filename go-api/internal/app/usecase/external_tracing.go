package usecase

import (
	"context"

	"github.com/langgenius/dify/go-api/internal/app/domain"
)

func (s *Service) ExternalTraceAdmin(ctx context.Context, sc domain.Scope, provider string) error {
	if _, err := s.ExternalAccess(ctx, sc, true, false); err != nil {
		return err
	}
	if _, _, err := s.Apps.ExternalDetail(ctx, sc); err != nil {
		return err
	}
	if provider != "" && len(domain.TraceSecrets(provider)) == 0 {
		return domain.ErrTraceProvider
	}
	return nil
}

func (s *Service) ExternalTraceSettings(ctx context.Context, sc domain.Scope, provider string) (domain.View, error) {
	if provider == "" {
		list, err := s.Apps.ExternalTraceConfigs(ctx, sc)
		if err != nil {
			return nil, err
		}
		var enabled *string
		for _, cfg := range list {
			if !cfg.Enabled {
				continue
			}
			if enabled != nil {
				return nil, domain.ErrExternalConflict
			}
			enabled = &cfg.Provider
		}
		return domain.View{"enabled_provider": enabled, "providers": list}, nil
	}
	current, err := s.Apps.ExternalTraceConfig(ctx, sc, provider)
	if err != nil {
		return nil, err
	}
	var view domain.View
	if current != nil {
		view, err = current.Present()
	}
	return domain.View{"configuration": view}, err
}

func (s *Service) SaveExternalTraceSettings(ctx context.Context, sc domain.Scope, provider string, in domain.ExternalTraceForm) (domain.View, error) {
	if in.Enabled == nil || in.Capture == nil || in.Revision == nil || *in.Revision < 0 || in.Config == nil {
		return nil, domain.ErrExternalInput
	}
	current, err := s.Apps.ExternalTraceConfig(ctx, sc, provider)
	if err != nil {
		return nil, err
	}
	var old *domain.TraceConfig
	if current != nil {
		old = &domain.TraceConfig{Provider: provider, Encrypted: current.Encrypted}
	}
	if current == nil && *in.Revision != 0 || current != nil && current.Revision != *in.Revision {
		return nil, domain.ErrExternalConflict
	}
	cipher, err := s.prepareTraceConfig(ctx, sc, provider, in.Config, old)
	if err != nil {
		return nil, err
	}
	c := domain.ExternalTraceConfig{Provider: provider, Enabled: *in.Enabled, Capture: *in.Capture, Revision: *in.Revision, Encrypted: cipher}
	if err = s.Apps.SaveExternalTraceConfig(ctx, sc, c, false); err != nil {
		return nil, err
	}
	c.Revision++
	return c.Present()
}
