package usecase

import (
	"context"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"time"
)

type SourceStore interface {
	SaveSourceAuthorization(context.Context, domain.SourceAuthorization) (string, error)
	TakeSourceAuthorization(context.Context, string) (domain.SourceAuthorization, error)
	SourceClient(context.Context, string, domain.SourceProvider) (domain.SourceClient, error)
	SetSourceClient(context.Context, domain.Scope, domain.SourceProvider, domain.SourceClient, domain.SourceClient) error
	VisibleSources(context.Context, domain.Scope, domain.SourceProvider) ([]domain.SourceCredential, error)
	EditSource(context.Context, domain.Scope, domain.SourceProvider, domain.SourceEdit) error
	ReadIndexSource(context.Context, domain.Scope, string, string) (domain.IndexSource, error)
	SyncSources(context.Context, domain.Scope, string, string, domain.Object) error
	BoundNotionPages(context.Context, domain.Scope) (map[string]bool, error)
	CrawlStarted(context.Context, domain.CrawlRef) float64
	MarkCrawl(context.Context, domain.CrawlRef, time.Time)
	SourceCredential(context.Context, domain.Scope, domain.SourceProvider, string, bool) (domain.SourceCredential, error)
}

func (s *Service) sourceCredentials(ctx context.Context, a domain.Scope, p domain.SourceProvider, selected string, stored bool) (domain.Object, error) {
	r, err := s.Store.SourceCredential(ctx, a, p, selected, stored)
	if err != nil || r.ID == "" {
		return nil, err
	}
	if s.Vault == nil || r.Expires > 0 && r.Expires <= time.Now().Unix() {
		return nil, domain.ErrSourceCredential
	}
	secrets := []string{p.Secret}
	if r.AuthType == "oauth2" {
		secrets = append(secrets, "access_token", "refresh_token")
	}
	c, err := s.Vault.Decrypt(ctx, a.Tenant, r.Sealed, secrets)
	if err != nil {
		return nil, domain.ErrSourceCredential
	}
	return domain.Object(c), nil
}

func (s *Service) WebAccess(ctx context.Context, a domain.Scope, provider string) (domain.WebAccess, error) {
	p, err := domain.LookupSource(provider)
	if err != nil || p.DefaultURL == "" {
		return domain.WebAccess{}, domain.Invalid("Invalid website provider.")
	}
	// Website jobs belong to the workspace default integration. An actor's
	// personal fallback could point at a different endpoint after handoff.
	c, err := s.sourceCredentials(ctx, a, p, "", true)
	if err != nil {
		return domain.WebAccess{}, err
	}
	return p.Website(c)
}

func (s *Service) SyncSources(ctx context.Context, a domain.Scope, id, kind string) error {
	var expected domain.Object
	if kind == "website_crawl" {
		doc, err := s.Store.Document(ctx, a, id, "without")
		if err != nil {
			return err
		}
		if doc["data_source_type"] != kind {
			return domain.Invalid("Document is not a website document.")
		}
		if doc["archived"] == true {
			return domain.ErrArchived
		}
		expected = domain.Child(doc["data_source_info"])
		if _, _, err = s.storedWebsite(ctx, a.Tenant, expected); err != nil {
			return err
		}
	}
	return s.Store.SyncSources(ctx, a, id, kind, expected)
}
