package usecase

import (
	"context"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

var upgradeModels = []struct{ field, kind string }{
	{"embedding", "text-embedding"}, {"rerank", "rerank"}, {"reasoning", "llm"},
}

func upgradeTarget(kind string, c domain.UpgradeModel) provider.Target {
	id, _ := provider.ModelID(c.Provider)
	return provider.Target{Provider: id, Model: c.Model, Type: kind}
}

func (s *Service) PrepareUpgrade(ctx context.Context, a domain.Scope, catalog ModelCatalog) (domain.UpgradePreparation, error) {
	p, err := s.Store.UpgradePreferences(ctx, a)
	if err != nil {
		return domain.UpgradePreparation{}, err
	}
	out := domain.UpgradePreparation{UpgradeDiscovery: domain.DiscoverUpgrade(p.Latest, s.Spaces != nil, p.Provider)}
	if out.CanUpgrade {
		out.Models, err = upgradeSuggestions(ctx, a, catalog, p)
	}
	return out, err
}

func upgradeSuggestions(ctx context.Context, a domain.Scope, catalog ModelCatalog, p domain.UpgradePreferences) (map[string]domain.UpgradeSuggestion, error) {
	if catalog == nil {
		return nil, domain.ErrProductOperation
	}
	var targets []provider.Target
	for _, slot := range upgradeModels {
		for _, m := range []domain.UpgradeModel{p.Legacy[slot.kind], p.Defaults[slot.kind]} {
			if m.Present() {
				targets = append(targets, upgradeTarget(slot.kind, m))
			}
		}
	}
	states, err := catalog.ModelStates(ctx, provider.Scope{Tenant: a.Tenant, Account: a.Account}, targets)
	if err != nil {
		return nil, err
	}
	out := make(map[string]domain.UpgradeSuggestion, len(upgradeModels))
	for _, slot := range upgradeModels {
		chosen, source := p.Legacy[slot.kind], "legacy"
		if fallback := p.Defaults[slot.kind]; fallback.Present() && states[upgradeTarget(slot.kind, chosen)] != "active" {
			chosen, source = fallback, "workspace_default"
		}
		status := "missing"
		var suggestion domain.UpgradeSuggestion
		if chosen.Present() {
			suggestion.Value, suggestion.Source = &chosen, &source
			status = states[upgradeTarget(slot.kind, chosen)]
			if status == "" {
				status = "not_found"
			}
		}
		if status == "active" {
			suggestion.Available = true
		} else {
			suggestion.Reason = &status
		}
		out[slot.field] = suggestion
	}
	return out, nil
}
