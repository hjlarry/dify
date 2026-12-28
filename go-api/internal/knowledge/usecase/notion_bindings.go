package usecase

import (
	"context"
	"net/url"
	"strings"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

type NotionBindings interface {
	NotionBindings(context.Context, string) ([]domain.NotionBinding, error)
	ReadNotionBinding(context.Context, string, string) (domain.NotionBinding, error)
	BindNotion(context.Context, domain.Scope, domain.NotionBinding) error
	SyncNotionBinding(context.Context, string, domain.NotionBinding, domain.Object) error
	ToggleNotionBinding(context.Context, string, string, string) error
}

type NotionAuthorization interface {
	BindNotion(context.Context, domain.NotionGrant) (domain.NotionBinding, error)
	SyncNotion(context.Context, domain.NotionBinding) (domain.Object, error)
}
type NotionConfig struct {
	Gateway                                NotionAuthorization
	ClientID, ClientSecret, InternalSecret string
	Internal                               bool
}

func (s *Service) NotionIntegrations(ctx context.Context, a domain.Scope) ([]domain.Object, error) {
	rows, err := s.Store.NotionBindings(ctx, a.Tenant)
	if err != nil {
		return nil, err
	}
	link := strings.TrimRight(s.Auth.Config.ConsoleAPIURL, "/") + "/console/api/oauth/data-source/notion"
	items := make([]domain.Object, len(rows))
	for i, b := range rows {
		// Return only fields in DataSourceIntegrateWorkspaceResponse, including
		// for legacy rows where the stored object contains provider metadata.
		w := b.Workspace
		raw, _ := w["pages"].([]any)
		pages := make([]domain.Object, 0, len(raw))
		for _, row := range raw {
			p := domain.Child(row)
			pages = append(pages, domain.Object{"page_id": p["page_id"], "page_name": p["page_name"], "page_icon": domain.NotionIcon(domain.Child(p["page_icon"])), "parent_id": p["parent_id"], "type": p["type"]})
		}
		info := domain.Object{"workspace_name": w["workspace_name"], "workspace_icon": w["workspace_icon"], "workspace_id": w["workspace_id"], "total": w["total"], "pages": pages}
		items[i] = domain.Object{"id": b.ID, "provider": "notion", "created_at": b.Created, "link": link, "is_bound": true, "disabled": false, "source_info": info}
	}
	return items, nil
}
func (s *Service) NotionConsent(ctx context.Context, a domain.Scope) (string, error) {
	c := s.NotionOAuth
	if !c.Internal {
		redirect := strings.TrimRight(s.Auth.Config.ConsoleAPIURL, "/") + "/console/api/oauth/data-source/callback/notion"
		return "https://api.notion.com/v1/oauth/authorize?client_id=" + url.QueryEscape(c.ClientID) + "&response_type=code&redirect_uri=" + url.QueryEscape(redirect) + "&owner=user", nil
	}
	if c.InternalSecret == "" {
		return "", domain.ErrSourceClient
	}
	return "internal", s.bindNotion(ctx, a, domain.NotionGrant{Internal: c.InternalSecret, Tenant: a.Tenant})
}
func (s *Service) BindNotion(ctx context.Context, a domain.Scope, code string) error {
	redirect := strings.TrimRight(s.Auth.Config.ConsoleAPIURL, "/") + "/console/api/oauth/data-source/callback/notion"
	return s.bindNotion(ctx, a, domain.NotionGrant{Client: s.NotionOAuth.ClientID, Secret: s.NotionOAuth.ClientSecret, Redirect: redirect, Code: code})
}
func (s *Service) bindNotion(ctx context.Context, a domain.Scope, g domain.NotionGrant) error {
	b, err := s.NotionOAuth.Gateway.BindNotion(ctx, g)
	if err != nil {
		return err
	}
	return s.Store.BindNotion(ctx, a, b)
}

func (s *Service) SyncNotionBinding(ctx context.Context, a domain.Scope, id string) error {
	b, err := s.Store.ReadNotionBinding(ctx, a.Tenant, id)
	if err != nil {
		return err
	}
	updated, err := s.NotionOAuth.Gateway.SyncNotion(ctx, b)
	if err != nil {
		return err
	}
	return s.Store.SyncNotionBinding(ctx, a.Tenant, b, updated)
}
