package repo

import (
	"context"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) StoredProviders(ctx context.Context, tenant, kind string) ([]domain.StoredProvider, error) {
	q := sqlc.New(s.Pool)
	out := []domain.StoredProvider{}
	switch kind {
	case "api":
		rows, err := q.APIToolCatalog(ctx, tenant)
		if err != nil {
			return nil, err
		}
		for _, p := range rows {
			out = append(out, domain.StoredProvider{
				ID: p.ID, Author: p.Author, Name: p.Name, Label: p.Name, Description: p.Description, Icon: p.Icon, Labels: p.Labels,
				API: domain.APITool{Tools: p.ToolsStr, Credentials: p.CredentialsStr},
			})
		}
	case "workflow":
		rows, err := q.WorkflowToolCatalog(ctx, sqlc.WorkflowToolCatalogParams{Tenant: tenant})
		if err != nil {
			return nil, err
		}
		for i, p := range rows {
			// Skip stale or ambiguous publications, just as resolution rejects them.
			if i > 0 && p.ID == rows[i-1].ID || i+1 < len(rows) && p.ID == rows[i+1].ID {
				continue
			}
			out = append(out, publishedTool(p))
		}
	case "mcp":
		rows, err := q.MCPToolCatalog(ctx, tenant)
		if err != nil {
			return nil, err
		}
		for _, p := range rows {
			out = append(out, domain.StoredProvider{
				ID: p.ID, Author: p.Author, Name: p.Name, Label: p.Name, Icon: p.Icon, UpdatedAt: p.Changed, UploadedIcon: p.Uploaded,
				MCP: domain.MCPTool{Server: p.ServerIdentifier, URL: p.ServerUrl, Mode: p.IdentityMode, Headers: p.Headers, Credentials: p.Credentials, Authed: p.Authed, Tools: p.Tools, Timeout: p.Timeout, ReadTimeout: p.SseReadTimeout},
			})
		}
	default:
		return nil, domain.ErrMissing
	}
	return out, nil
}

// LogToolIcons never loads credentials, executable workflows or MCP server URLs.
func (s *Store) LogToolIcons(ctx context.Context, tenant string, refs []domain.ToolRef) (map[domain.ToolRef]domain.StoredIcon, error) {
	args := sqlc.LogToolIconsParams{Tenant: tenant}
	for _, ref := range refs {
		if ref.Kind == "mcp" {
			args.Aliases = append(args.Aliases, ref.ID)
		}
		if id, err := uuid.Parse(ref.ID); err == nil {
			args.Ids = append(args.Ids, id.String())
		}
	}
	rows, err := sqlc.New(s.Pool).LogToolIcons(ctx, args)
	if err != nil {
		return nil, err
	}
	icons := make(map[domain.ToolRef]domain.StoredIcon, len(rows))
	for _, r := range rows {
		key := domain.ToolRef{Kind: r.Kind, ID: r.ID}
		icons[key] = domain.StoredIcon{Value: r.Icon, Uploaded: r.Uploaded}
		if r.Alias == "" {
			continue
		}
		// An exact provider ID takes precedence over a server alias.
		key.ID = r.Alias
		if _, exists := icons[key]; !exists {
			icons[key] = domain.StoredIcon{Value: r.Icon, Uploaded: r.Uploaded}
		}
	}
	out := map[domain.ToolRef]domain.StoredIcon{}
	for _, ref := range refs {
		key := ref
		if id, err := uuid.Parse(ref.ID); err == nil {
			key.ID = id.String()
		}
		if icon, ok := icons[key]; ok {
			out[ref] = icon
		}
	}
	return out, nil
}

func (s *Store) PublicToolDeclarations(ctx context.Context, tenant string) ([]domain.ToolDeclarations, error) {
	rows, err := sqlc.New(s.Pool).PublicToolDeclarations(ctx, tenant)
	if err != nil {
		return nil, err
	}
	out := make([]domain.ToolDeclarations, 0, len(rows))
	for _, r := range rows {
		out = append(out, domain.ToolDeclarations{Kind: r.Kind, Provider: r.Provider, Label: r.Label, Description: r.Description, Actions: r.Actions, Authed: r.Authed})
	}
	return out, nil
}
