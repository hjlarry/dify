package repo

import (
	"context"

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
		rows, err := q.WorkflowToolCatalog(ctx, tenant)
		if err != nil {
			return nil, err
		}
		for i, p := range rows {
			// Skip stale or ambiguous publications, just as resolution rejects them.
			if i > 0 && p.ID == rows[i-1].ID || i+1 < len(rows) && p.ID == rows[i+1].ID {
				continue
			}
			out = append(out, domain.StoredProvider{
				ID: p.ID, Author: p.Author, Name: p.Name, Label: p.Label, Description: p.Description, Icon: p.Icon, Labels: p.Labels,
				Workflow: domain.WorkflowTool{App: p.AppID, Parameters: p.ParameterConfiguration, Graph: p.Graph, Features: p.Features},
			})
		}
	case "mcp":
		rows, err := q.MCPToolCatalog(ctx, tenant)
		if err != nil {
			return nil, err
		}
		for _, p := range rows {
			out = append(out, domain.StoredProvider{
				ID: p.ID, Author: p.Author, Name: p.Name, Label: p.Name, Icon: p.Icon, UpdatedAt: p.Changed, UploadedIcon: p.Uploaded,
				MCP: domain.MCPTool{Server: p.ServerIdentifier, URL: p.ServerUrl, Mode: p.IdentityMode, Authed: p.Authed, Tools: p.Tools, Timeout: p.Timeout, ReadTimeout: p.SseReadTimeout},
			})
		}
	default:
		return nil, domain.ErrMissing
	}
	return out, nil
}
