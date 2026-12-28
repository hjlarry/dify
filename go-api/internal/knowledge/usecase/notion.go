package usecase

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

type NotionReader interface {
	Extract(context.Context, string, string, string) (string, error)
	LastEdited(context.Context, string, string, string) (string, error)
}
type OnlineDocuments interface {
	OnlineDocuments(context.Context, provider.Dispatch, func(domain.Object) error) error
}

func (s *Service) notionCredentials(ctx context.Context, a domain.Scope, id string, stored bool) (domain.Object, error) {
	if uuid.Validate(id) != nil {
		return nil, domain.ErrNotionCredential
	}
	p, _ := domain.LookupSource("notion_datasource")
	c, err := s.sourceCredentials(ctx, a, p, id, stored)
	if errors.Is(err, domain.ErrSourceCredential) || err == nil && domain.Text(c[p.Secret]) == "" {
		return nil, domain.ErrNotionCredential
	}
	return c, err
}
func (s *Service) NotionPages(ctx context.Context, a domain.Scope, credential string) (domain.Object, error) {
	var bound map[string]bool
	if a.Dataset != "" {
		ds, err := s.Store.Dataset(ctx, a)
		if err != nil {
			return nil, err
		}
		if ds["data_source_type"] != "notion_import" {
			return nil, domain.Invalid("Dataset is not notion type.")
		}
		bound, err = s.Store.BoundNotionPages(ctx, a)
		if err != nil {
			return nil, err
		}
	}
	c, err := s.notionCredentials(ctx, a, credential, false)
	if err != nil {
		return nil, err
	}
	if s.Online == nil {
		return nil, domain.ErrNotionCredential
	}
	p, _ := domain.LookupSource("notion_datasource")
	d := provider.Dispatch{Tenant: a.Tenant, User: a.Account, ID: provider.ID{Plugin: p.Plugin, Name: p.Name}, Credentials: c}
	workspaces := []domain.Object{}
	byID := map[string]domain.Object{}
	err = s.Online.OnlineDocuments(ctx, d, func(w domain.Object) error {
		id := domain.Text(w["workspace_id"])
		ws := byID[id]
		if ws == nil {
			ws = domain.Object{"workspace_id": w["workspace_id"], "workspace_name": w["workspace_name"], "workspace_icon": w["workspace_icon"], "pages": []domain.Object{}}
			workspaces = append(workspaces, ws)
			byID[id] = ws
		}
		pages := ws["pages"].([]domain.Object)
		raw, _ := w["pages"].([]any)
		for _, v := range raw {
			row := domain.Child(v)
			kind := domain.Text(row["type"])
			if kind != "page" && kind != "database" {
				continue
			}
			id := domain.Text(row["page_id"])
			pages = append(pages, domain.Object{"page_id": id, "page_name": domain.Text(row["page_name"]), "parent_id": row["parent_id"], "type": kind, "page_icon": domain.NotionIcon(domain.Child(row["page_icon"])), "is_bound": bound[id]})
		}
		ws["pages"] = pages
		return nil
	})
	return domain.Object{"notion_info": workspaces}, err
}
func (s *Service) PreviewNotion(ctx context.Context, a domain.Scope, id, page, kind string) (string, error) {
	if kind != "page" && kind != "database" {
		return "", domain.Invalid("Invalid Notion page type.")
	}
	key, err := s.notionCredentials(ctx, a, id, false)
	if err != nil {
		return "", err
	}
	return s.Notion.Extract(ctx, domain.Text(key["integration_secret"]), page, kind)
}

// A legacy token applies only to stored documents that predate credential
// IDs. A revoked or malformed ID must not switch to the integration token.
func (s *Service) storedNotionToken(ctx context.Context, tenant string, info domain.Object) (string, error) {
	if info["credential_id"] == nil && s.NotionToken != "" {
		return s.NotionToken, nil
	}
	key, err := s.notionCredentials(ctx, domain.Scope{Tenant: tenant}, domain.Text(info["credential_id"]), true)
	if err != nil {
		return "", err
	}
	return domain.Text(key["integration_secret"]), nil
}
func (s *Service) NotionText(ctx context.Context, tenant string, info domain.Object) (string, error) {
	token, err := s.storedNotionToken(ctx, tenant, info)
	if err != nil {
		return "", err
	}
	return s.Notion.Extract(ctx, token, domain.Text(info["notion_page_id"]), domain.Text(info["type"]))
}
