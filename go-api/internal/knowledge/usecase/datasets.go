package usecase

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/langgenius/dify/go-api/internal/commercial"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

type Datasets interface {
	History(context.Context, domain.Scope, domain.FilterPage) (domain.Page, error)
	RelatedApps(context.Context, domain.Scope) ([]domain.Object, error)
	ClaimUpgradeReconciliation(context.Context) (*domain.UpgradeReconciliation, error)
	RecordUpgradeDocument(context.Context, *domain.UpgradeReconciliation, domain.UpgradeProgress) error
	ReleaseUpgradeReconciliation(context.Context, *domain.UpgradeReconciliation) error
	ClaimUpgrade(context.Context) (*domain.UpgradeStep, error)
	SettleUpgrade(context.Context, domain.UpgradeStep, domain.UpgradeOutcome) error
	RememberUpgradeStage(context.Context, domain.UpgradeStep, string) error
	ReplayUpgrade(context.Context, domain.Scope, string, *domain.UpgradeModels) (*domain.UpgradeJob, error)
	SnapshotUpgrade(context.Context, domain.Scope, string, domain.UpgradeModels) (*domain.UpgradeJob, error)
	RetryUpgrade(context.Context, domain.Scope, string) error
	UpgradePreferences(context.Context, domain.Scope) (domain.UpgradePreferences, error)
	UpgradeJob(context.Context, domain.Scope, string) (*domain.UpgradeJob, error)
	RecoverableUpgrades(context.Context, domain.Scope) ([]domain.UpgradeJob, error)
	Datasets(context.Context, domain.Scope, domain.DatasetFilter) (domain.Page, error)
	Dataset(context.Context, domain.Scope) (domain.Object, error)
	SaveDataset(context.Context, domain.Scope, domain.DatasetChange) (string, error)
	RemoveDataset(context.Context, domain.Scope) error
	WorkspaceDatasetIDs(ctx context.Context, tenant string) ([]string, error)
	RemoveWorkspaceDataset(ctx context.Context, tenant, dataset string) error
}
type ModelCatalog interface {
	Models
	ModelStates(context.Context, provider.Scope, []provider.Target) (map[provider.Target]string, error)
	AvailableModels(context.Context, provider.Scope, string) ([]provider.Object, error)
}
type Models interface {
	Resolve(context.Context, provider.Scope, provider.Target) (provider.Model, error)
}

func (s *Service) model(ctx context.Context, a domain.Scope, typ, providerName, name string) (provider.Model, error) {
	t := provider.Target{Type: typ}
	if name != "" || providerName != "" {
		id, err := provider.ParseID(providerName)
		if err != nil || name == "" {
			return provider.Model{}, domain.Invalid("Invalid model configuration.")
		}
		t.Provider, t.Model = id, name
	}
	if s.Models == nil {
		return provider.Model{}, domain.Invalid("Model provider is unavailable.")
	}
	m, err := s.Models.Resolve(ctx, provider.Scope{Tenant: a.Tenant, Account: a.Account}, t)
	if err != nil || m.Tenant != a.Tenant || m.Type != typ || m.Name == "" || name != "" && (m.Name != name || m.ID != t.Provider) {
		return provider.Model{}, domain.Invalid("Model provider is unavailable.")
	}
	return m, nil
}

func (s *Service) available(ctx context.Context, a domain.Scope, rows []domain.Object, listing bool) {
	known := map[[2]string]bool{}
	for _, row := range rows {
		providerName, name := domain.Text(row["embedding_model_provider"]), domain.Text(row["embedding_model"])
		if row["indexing_technique"] != "high_quality" || listing && providerName == "" {
			row["embedding_available"] = true
			continue
		}
		key := [2]string{providerName, name}
		if _, ok := known[key]; !ok {
			if providerName != "" && name != "" {
				_, err := s.model(ctx, a, "text-embedding", providerName, name)
				known[key] = err == nil
			}
		}
		row["embedding_available"] = known[key]
	}
}

func (s *Service) List(ctx context.Context, a domain.Scope, f domain.DatasetFilter) (domain.Page, error) {
	if err := s.Visibility(ctx, &a, true); err != nil {
		return domain.Page{}, err
	}
	f.UpgradesEnabled = s.Spaces != nil
	page, err := s.Store.Datasets(ctx, a, f)
	if err == nil {
		s.available(ctx, a, page.Data, true)
	}
	return page, err
}

func (s *Service) Detail(ctx context.Context, a domain.Scope) (domain.Object, error) {
	if err := s.Visibility(ctx, &a, false); err != nil {
		return nil, err
	}
	row, err := s.Store.Dataset(ctx, a)
	if err != nil {
		return nil, err
	}
	s.available(ctx, a, []domain.Object{row}, false)
	return row, nil
}

func (s *Service) prepareModels(ctx context.Context, a domain.Scope, d *domain.DatasetChange) error {
	if d.Model != "" || d.Technique == "high_quality" && a.Dataset == "" {
		m, err := s.model(ctx, a, "text-embedding", d.ModelProvider, d.Model)
		if err != nil {
			return err
		}
		d.ModelProvider, d.Model = m.ID.String(), m.Name
	}
	if d.Retrieval["reranking_enable"] == true && d.Retrieval["reranking_mode"] != "weighted_score" {
		rerank := domain.Child(d.Retrieval["reranking_model"])
		if _, err := s.model(ctx, a, "rerank", domain.Text(rerank["reranking_provider_name"]), domain.Text(rerank["reranking_model_name"])); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) Save(ctx context.Context, a domain.Scope, d domain.DatasetChange) (domain.Object, error) {
	if err := d.Validate(a); err != nil {
		return nil, err
	}
	if err := s.prepareModels(ctx, a, &d); err != nil {
		return nil, err
	}
	creating := a.Dataset == ""
	id, err := s.Store.SaveDataset(ctx, a, d)
	if err != nil {
		return nil, err
	}
	a.Dataset = id
	if creating && a.RBAC {
		if err = s.initializeDatasetAccess(ctx, a); err != nil {
			return nil, err
		}
	}
	row, err := s.Detail(ctx, a)
	if err != nil && creating && a.RBAC {
		return nil, s.recoverDataset(ctx, a, err)
	}
	if err == nil && creating && a.Service() {
		delete(row, "partial_member_list")
	}
	return row, err
}

func (s *Service) initializeDatasetAccess(ctx context.Context, a domain.Scope) error {
	t := commercial.AccessTarget{Kind: "dataset", Resource: a.Dataset, Tenant: a.Tenant, Actor: a.Account}
	automatic := s.Auth.Config.RBACDatasetAutoInclude
	_, err := s.Auth.Enterprise.ResourceWhitelist(ctx, t, &automatic)
	if err == nil {
		err = s.Auth.Enterprise.SyncCreator(ctx, t.Tenant, t.Actor, t.Kind, t.Resource)
	}
	if err == nil && automatic {
		err = s.Auth.IncludeWorkspaceMembers(ctx, t)
	}
	if err != nil {
		return s.recoverDataset(ctx, a, err)
	}
	return nil
}

func (s *Service) recoverDataset(ctx context.Context, a domain.Scope, original error) error {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	if err := s.Store.RemoveDataset(cleanup, a); err != nil && !errors.Is(err, domain.ErrMissing) {
		return fmt.Errorf("dataset %s creation recovery failed: %w", a.Dataset, errors.Join(err, original))
	}
	return original
}
