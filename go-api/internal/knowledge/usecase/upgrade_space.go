package usecase

import (
	"context"
	"fmt"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

// Jobs created before explicit model selections were persisted resolve
// the captured preferences once. Never re-read the mutable old dataset.
func upgradeProfile(ctx context.Context, a domain.Scope, catalog ModelCatalog, j domain.UpgradeStep) (domain.Object, error) {
	if len(j.Profile) > 0 {
		return j.Profile, nil
	}
	retrieval, _ := j.Config["retrieval_model"].(domain.Object)
	rerank, _ := retrieval["reranking_model"].(domain.Object)
	preferences := domain.UpgradePreferences{Defaults: j.Defaults, Legacy: map[string]domain.UpgradeModel{
		"text-embedding": {Model: domain.Text(j.Config["embedding_model"]), Provider: domain.Text(j.Config["embedding_model_provider"])},
		"rerank":         {Model: domain.Text(rerank["reranking_model_name"]), Provider: domain.Text(rerank["reranking_provider_name"])},
	}}
	models, err := resolveUpgrade(ctx, a, catalog, preferences)
	if err != nil {
		return nil, err
	}
	return models.Configuration(retrieval)
}

func (s *Service) createUpgradeSpace(ctx context.Context, catalog ModelCatalog, j domain.UpgradeStep) domain.UpgradeOutcome {
	actor := domain.Scope{Tenant: j.Tenant, Account: j.Owner, RBAC: s.Auth.Config.RBACEnabled}
	profile, err := upgradeProfile(ctx, actor, catalog, j)
	if err != nil {
		return domain.UpgradeFailure("Workspace upgrade models are unavailable")
	}
	if len(j.Dataset) < 12 || len(j.Job) < 8 {
		return domain.UpgradeFailure("Invalid Dataset upgrade reference")
	}
	limit := func(field string, n int) string {
		text := []rune(domain.Text(j.Config[field]))
		return string(text[:min(n, len(text))])
	}
	body := domain.Object{
		"name": limit("name", 40), "slug": fmt.Sprintf("legacy-%s-%s", j.Dataset[:12], j.Job[:8]),
		"visibility": "only_me", "icon": j.Config["icon"], "embedding": profile["embedding"], "retrieval": profile["retrieval"],
		"idempotency_key": "upgrade:" + j.Job + ":space",
	}
	if description := limit("description", 2000); description != "" {
		body["description"] = description
	}
	created, err := s.CreateProductSpace(ctx, actor, body)
	if err != nil || created.Control == "" {
		return domain.UpgradeFailure("KnowledgeFS Space provisioning failed")
	}
	return domain.UpgradeOutcome{Next: "waiting_for_space", Control: created.Control, Profile: profile, Pending: true}
}

func waitUpgradeSpace(j domain.UpgradeStep) domain.UpgradeOutcome {
	if j.Control == "" {
		return domain.UpgradeFailure("Upgrade Space reference is missing")
	}
	switch j.SpaceState {
	case "":
		return domain.UpgradeFailure("Upgrade Space was not found")
	case "provisioning":
		return domain.UpgradeOutcome{Pending: true}
	case "active":
		if j.TotalSources > 0 {
			return domain.UpgradeOutcome{Next: "creating_sources"}
		}
		return domain.UpgradeOutcome{Next: "submitting_documents"}
	default:
		return domain.UpgradeFailure("KnowledgeFS Space provisioning failed in " + j.SpaceState)
	}
}
