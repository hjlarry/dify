package usecase

import (
	"context"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

type upgradeSpaceStore struct {
	creationStore
	made domain.SpaceCreation
}

func (s *upgradeSpaceStore) CreateSpace(_ context.Context, a domain.Scope, c domain.SpaceCreation) (domain.SpaceCreated, error) {
	if err := c.Prepare(a.Tenant, a.Account); err != nil {
		return domain.SpaceCreated{}, err
	}
	s.made = c
	return domain.SpaceCreated{Control: c.Request.Control, State: "provisioning"}, nil
}

type upgradeCatalog struct{ ModelCatalog }

func (upgradeCatalog) ModelStates(_ context.Context, _ provider.Scope, targets []provider.Target) (map[provider.Target]string, error) {
	states := map[provider.Target]string{}
	for _, t := range targets {
		if t.Model != "missing" {
			states[t] = "active"
		}
	}
	return states, nil
}
func TestUpgradeSpace(t *testing.T) {
	svc, target, _ := productService(t)
	store := &upgradeSpaceStore{}
	svc.Store = store
	ctx := t.Context()
	j := domain.UpgradeStep{Job: uuid.NewString(), Tenant: target.Tenant, Owner: target.User, Dataset: uuid.NewString(), Stage: "validating",
		Config: domain.Object{"name": strings.Repeat("🐋", 45), "description": strings.Repeat("测", 2010), "icon": "builtin:knowledge", "embedding_model": "old", "embedding_model_provider": "demo",
			"retrieval_model": domain.Object{"top_k": 73, "reranking_model": domain.Object{"reranking_model_name": "missing", "reranking_provider_name": "demo"}}},
		Defaults: map[string]domain.UpgradeModel{"text-embedding": {Provider: "demo", Model: "new"}, "llm": {Provider: "demo", Model: "chat"}, "rerank": {Provider: "demo", Model: "ranking"}}}
	out := svc.createUpgradeSpace(ctx, upgradeCatalog{}, j)
	r := store.made.Request
	if !out.Pending || out.Control == "" || out.Next != "waiting_for_space" || store.made.Visibility != "only_me" || store.made.Owner != j.Owner || len(store.made.Members) != 0 ||
		r.IdempotencyKey != "upgrade:"+j.Job+":space" || r.Slug != "legacy-"+j.Dataset[:12]+"-"+j.Job[:8] || r.Name != strings.Repeat("🐋", 40) || r.Description == nil || utf8.RuneCountInString(*r.Description) != 2000 {
		t.Fatal(out, store.made)
	}
	if r.Model["model"] != "old" || r.Profile["rerank"].(domain.Object)["model"].(domain.Object)["model"] != "ranking" {
		t.Fatal(r)
	}
	j.Profile, j.Defaults = out.Profile, nil
	again := svc.createUpgradeSpace(ctx, nil, j)
	if !again.Pending || store.made.Request.OperationID != r.OperationID {
		t.Fatal(again, store.made)
	}
	j.Control = out.Control
	j.SpaceState = "provisioning"
	if !waitUpgradeSpace(j).Pending {
		t.Fatal("advanced before active")
	}
	j.SpaceState = "revoked"
	if waitUpgradeSpace(j).Failure == "" {
		t.Fatal("used revoked space")
	}
	j.SpaceState = "active"
	if waitUpgradeSpace(j).Next != "submitting_documents" {
		t.Fatal("not ready for files")
	}
	j.TotalSources = 1
	if waitUpgradeSpace(j).Next != "creating_sources" {
		t.Fatal("skipped sources")
	}
	j.Profile = nil
	if svc.createUpgradeSpace(ctx, upgradeCatalog{}, j).Failure == "" {
		t.Fatal("accepted missing defaults")
	}
}
