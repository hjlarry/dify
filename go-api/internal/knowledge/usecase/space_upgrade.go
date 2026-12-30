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

type UpgradeIssues []domain.Object

func (UpgradeIssues) Error() string { return "One or more selected upgrade models are unavailable." }

func UpgradeChoices(raw domain.Object) (map[string]domain.UpgradeModel, error) {
	body, err := productPayload("UpgradeStartPayload", raw)
	if err != nil || body["models"] == nil {
		return nil, err
	}
	models, _ := body["models"].(domain.Object)
	choices := make(map[string]domain.UpgradeModel, len(upgradeModels))
	for _, slot := range upgradeModels {
		spec, _ := models[slot.field].(domain.Object)
		provider, _ := spec["provider"].(string)
		model, _ := spec["model"].(string)
		choices[slot.kind] = domain.UpgradeModel{Provider: provider, Model: model}
	}
	return choices, nil
}

func upgradeIntents(models map[string]domain.UpgradeModel) domain.UpgradeModels {
	intent := func(kind string) domain.UpgradeIntent {
		t := upgradeTarget(kind, models[kind])
		return domain.UpgradeIntent{Plugin: t.Provider.Plugin, Provider: t.Provider.Name, Model: t.Model}
	}
	return domain.UpgradeModels{Embedding: intent("text-embedding"), Rerank: intent("rerank"), Reasoning: intent("llm")}
}

func (s *Service) StartUpgrade(ctx context.Context, a domain.Scope, catalog ModelCatalog, key string, choices map[string]domain.UpgradeModel) (*domain.UpgradeJob, error) {
	// A committed request stays replayable even if its model was later removed.
	var requested *domain.UpgradeModels
	if choices != nil {
		m := upgradeIntents(choices)
		requested = &m
	}
	if job, err := s.Store.ReplayUpgrade(ctx, a, key, requested); err != nil || job != nil {
		return job, err
	}
	p, err := s.Store.UpgradePreferences(ctx, a)
	if err != nil {
		return nil, err
	}
	if p.Provider == "external" {
		return nil, domain.UpgradeConflict("External-provider Datasets cannot be upgraded")
	}
	if choices != nil {
		p.Legacy = choices
		p.Defaults = nil
	}
	models, err := resolveUpgrade(ctx, a, catalog, p)
	if err != nil {
		return nil, err
	}
	return s.Store.SnapshotUpgrade(ctx, a, key, models)
}

func resolveUpgrade(ctx context.Context, a domain.Scope, catalog ModelCatalog, p domain.UpgradePreferences) (domain.UpgradeModels, error) {
	rec, err := upgradeSuggestions(ctx, a, catalog, p)
	if err != nil {
		return domain.UpgradeModels{}, err
	}
	chosen := map[string]domain.UpgradeModel{}
	var issues UpgradeIssues
	for _, slot := range upgradeModels {
		r := rec[slot.field]
		if r.Available {
			chosen[slot.kind] = *r.Value
			continue
		}
		issue := domain.Object{"field": slot.field, "reason": r.Reason, "model": nil, "provider": nil}
		if r.Value != nil {
			issue["provider"] = r.Value.Provider
			issue["model"] = r.Value.Model
		}
		issues = append(issues, issue)
	}
	if len(issues) > 0 {
		return domain.UpgradeModels{}, issues
	}
	return upgradeIntents(chosen), nil
}
