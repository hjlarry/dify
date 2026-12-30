package usecase

import (
	"cmp"
	"context"
	"time"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

type SourceStore interface {
	WorkspaceSourceMetadata(context.Context, string, domain.SourceProvider) ([]domain.SourceCredential, error)
	RefreshSource(context.Context, domain.Scope, domain.SourceProvider, string, bool, domain.RefreshSourceFunc) (domain.SourceCredential, error)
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

func (s *Service) sourceCredentials(ctx context.Context, a domain.Scope, p domain.SourceProvider, selected string, stored bool) (provider.Dispatch, error) {
	d := provider.Dispatch{Tenant: a.Tenant, User: a.Account, ID: provider.ID{Plugin: p.Plugin, Name: p.Name}}
	r, err := s.Store.SourceCredential(ctx, a, p, selected, stored)
	if err != nil || r.ID == "" {
		return d, err
	}
	var plugin provider.Datasource
	if r.AuthType == "oauth2" {
		plugin, err = s.oauthSource(ctx, a.Tenant, d.ID)
		if err != nil {
			return d, err
		}
	}
	return s.openSourceCredential(ctx, a, p, stored, r, plugin)
}

// Legacy API-key sources have one known secret. For installed plugins, use
// the exact same declaration for decryption, refresh and dispatch.
func (s *Service) openSourceCredential(ctx context.Context, a domain.Scope, p domain.SourceProvider, stored bool, r domain.SourceCredential, plugin provider.Datasource) (provider.Dispatch, error) {
	d := provider.Dispatch{Tenant: a.Tenant, User: a.Account, ID: provider.ID{Plugin: p.Plugin, Name: p.Name}, Identifier: plugin.Identifier}
	if s.Vault == nil {
		return d, domain.ErrSourceCredential
	}
	secrets := []string{p.Secret}
	var err error
	if plugin.Identifier != "" {
		fields, e := plugin.Fields(r.AuthType)
		if e != nil {
			return d, domain.ErrSourceCredential
		}
		secrets = provider.Secrets(fields)
	}
	if r.AuthType == "oauth2" {
		if r.NeedsRefresh() {
			r, err = s.Store.RefreshSource(ctx, a, p, r.ID, stored, func(ctx context.Context, current domain.SourceCredential) (string, int64, error) {
				request := d
				request.User = cmp.Or(a.Account, current.Owner)
				if request.User == "" {
					return "", 0, domain.ErrSourceCredential
				}
				client, e := s.sourceClient(ctx, a.Tenant, plugin)
				if e != nil {
					return "", 0, e
				}
				request.Credentials, e = s.Vault.Decrypt(ctx, a.Tenant, current.Sealed, secrets)
				if e != nil {
					return "", 0, domain.ErrSourceCredential
				}
				grant, e := s.SourcePlugins.RefreshOAuth(ctx, request, s.sourceRedirect(d.ID.String()), client)
				values, expires := grant.Credentials, grant.ExpiresAt
				if e != nil || len(values) == 0 || p.Secret != "" && domain.Text(values[p.Secret]) == "" {
					return "", 0, domain.ErrSourceOAuth
				}
				raw, e := s.Vault.Encrypt(ctx, a.Tenant, values, secrets)
				return raw, expires, e
			})
			if err != nil {
				return d, err
			}
		}
	} else if r.AuthType != "api-key" || r.NeedsRefresh() {
		return d, domain.ErrSourceCredential
	}
	d.Credentials, err = s.Vault.Decrypt(ctx, a.Tenant, r.Sealed, secrets)
	if err != nil {
		return d, domain.ErrSourceCredential
	}
	return d, nil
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
	return p.Website(c.Credentials)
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
