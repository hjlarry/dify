package usecase

import (
	"context"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"time"
)

type SourceStore interface {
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
