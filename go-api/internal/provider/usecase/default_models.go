package usecase

import (
	"context"
	"strings"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

// The operator can set a model before credentials exist. Keep the provider
// spelling as supplied, including the short 1.21.1 provider names.
func initialModels(raw string) (models []domain.InitialModel, automatic bool, err error) {
	seen := map[string]bool{}
	for _, part := range strings.Split(raw, ",") {
		if strings.TrimSpace(part) == "" {
			continue
		}
		fields := strings.SplitN(part, ":", 3)
		if len(fields) != 3 {
			return nil, false, domain.ErrInvalid
		}
		kind, provider, name := strings.TrimSpace(fields[0]), strings.TrimSpace(fields[1]), strings.TrimSpace(fields[2])
		if kind == "" || provider == "" || name == "" || seen[kind] {
			return nil, false, domain.ErrInvalid
		}
		seen[kind] = true
		if !domain.ValidType(kind) || utf8.RuneCountInString(provider) > 255 || utf8.RuneCountInString(name) > 255 {
			err = domain.ErrInvalid
			continue
		}
		models = append(models, domain.InitialModel{Type: kind, Provider: provider, Model: name})
	}
	return models, !seen["llm"], err
}

func (s *Service) workspaceDefaults(ctx context.Context, tenant string) ([]domain.InitialModel, error) {
	models, auto, invalid := initialModels(s.Auth.Config.DefaultModels)
	if !auto {
		return models, invalid
	}
	saved, err := s.Store.HasDefaultLLM(ctx, tenant)
	if err != nil {
		return models, err
	}
	if saved {
		return models, invalid
	}
	w, err := s.Workspace(ctx, domain.Scope{Tenant: tenant})
	if err != nil {
		return models, err
	}
	if _, saved := w.Config.Defaults["llm"]; saved {
		return models, invalid
	}
	if m, ok := w.Default("llm"); ok {
		models = append(models, domain.InitialModel{Type: "llm", Provider: m.Provider.String(), Model: m.Model, Automatic: true})
	}
	return models, invalid
}
