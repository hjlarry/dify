package usecase

import (
	"context"
	app "github.com/langgenius/dify/go-api/internal/app/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"slices"

	"github.com/langgenius/dify/go-api/internal/commercial"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	accounts "github.com/langgenius/dify/go-api/internal/identity/usecase"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

type Metadata interface {
	Metadata(context.Context, domain.Scope) (domain.Object, error)
	ChangeField(context.Context, domain.Scope, domain.Field, bool) (domain.Field, error)
	Builtin(context.Context, domain.Scope, bool) error
	DocumentMetadata(context.Context, domain.Scope, []domain.MetadataOperation) error
}

type Access interface {
	SpaceAuthority
	ActiveSpaceImageKey(context.Context, string, string) (bool, error)
	SourceKeys
	NotionBindings
	SourceStore
	Documents
	SearchStore
	EmbeddingStore
	Segments
	Jobs
	Templates
	GrantedTags(context.Context, domain.Scope) ([]app.Tag, error)
	Metadata
	Datasets
	Authenticate(context.Context, string, string) (domain.Scope, error)
	Access(context.Context, domain.Scope) error
	Keys(context.Context, domain.Scope) ([]domain.Key, error)
	CreateKey(context.Context, domain.Scope, domain.KeyBindings) (domain.Key, error)
	DeleteKey(context.Context, domain.Scope, string) error
	EnableAPI(context.Context, domain.Scope, bool) error
}

type Service struct {
	Spaces            *SpaceGateway
	SendInvestigation domain.SendInvestigation
	Rank              domain.Rerank
	Vectors           map[string]domain.VectorStore
	VectorThresholds  string
	ValidateSourceKey func(context.Context, domain.WebAccess) error
	NotionOAuth       NotionConfig
	SourcePlugins     SourcePlugins
	Generator         Generator
	ChildPreviewLimit int
	Notion            NotionReader
	NotionToken       string
	Online            OnlineDocuments
	Web               domain.WebGateway
	Vault             provider.Vault
	Embedding         EmbeddingClient
	TokenCounter      TokenCounter
	SegmentBatchLimit int
	SegmentLimit      int
	Files             Files
	External          domain.ExternalGateway
	Tags              app.Tags
	Auth              *accounts.Console
	Store             Access
	Models            Models
}

func legacyRole(role, scene string, admin bool) bool {
	switch role {
	case "owner", "admin":
		return true
	case "editor":
		return !admin
	case "dataset_operator":
		return scene != "credential_manage" && scene != "credential_create" && !admin && scene != "dataset_api_key_manage" && scene != "dataset_tag_manage"
	case "normal":
		return scene == "" || scene == "dataset_readonly" || scene == "dataset_document_download" || scene == "dataset_retrieval_recall" || scene == "dataset_use" || scene == "dataset_pipeline_test"
	}
	return false
}

func preview(keys []string) bool {
	return slices.Contains(keys, "dataset.acl.preview") || slices.Contains(keys, "dataset.preview") || slices.Contains(keys, "dataset.full_access")
}

func (s *Service) Console(ctx context.Context, dataset, scene string, admin bool) (domain.Scope, error) {
	sub, ok := identity.Console(ctx)
	if !ok {
		return domain.Scope{}, identity.ErrSession
	}
	a := domain.Scope{Tenant: sub.ID, Account: sub.AccountID, Role: sub.Role, Dataset: dataset, RBAC: s.Auth.Config.RBACEnabled}
	if !a.RBAC {
		if !legacyRole(sub.Role, scene, admin) {
			return a, domain.ErrForbidden
		}
	} else if scene != "" {
		kind := ""
		if dataset != "" {
			kind = "dataset"
		}
		ok, err := s.Auth.Enterprise.CheckAccess(ctx, a.Tenant, a.Account, scene, kind, dataset)
		if err != nil {
			return a, err
		}
		if !ok {
			return a, domain.ErrForbidden
		}
	}
	if err := s.Store.Access(ctx, a); err != nil {
		return a, err
	}
	return a, nil
}

// Load the list filter only for endpoints returning datasets. A restricted
// whitelist takes precedence over all grants, including the maintainer.
func (s *Service) Visibility(ctx context.Context, a *domain.Scope, list bool) error {
	if a.Service() {
		return nil
	}
	sub, ok := identity.Console(ctx)
	if !ok || sub.AccountID != a.Account || sub.ID != a.Tenant {
		return identity.ErrSession
	}
	p, err := s.Auth.Permissions(ctx, sub, commercial.Resources{Dataset: a.Dataset})
	if err != nil {
		return err
	}
	a.Permissions = p.Dataset
	if !list || !a.RBAC {
		return nil
	}
	scope, err := s.Auth.Enterprise.DatasetWhitelist(ctx, a.Tenant, a.Account)
	if err != nil {
		return err
	}
	if !scope.Unrestricted {
		a.Grants = scope.IDs
		return nil
	}
	a.Preview = preview(p.Dataset.Default) || preview(p.Workspace.Keys)
	a.IncludeOwn = slices.Contains(p.Workspace.Keys, "dataset.create_and_management")
	for _, grant := range p.Dataset.Overrides {
		if preview(grant.Keys) {
			a.Grants = append(a.Grants, grant.ResourceID)
		}
	}
	return nil
}
