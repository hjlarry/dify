package usecase

import (
	"context"
	"log/slog"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

func (c *Console) OpenMCPEnabled() bool {
	return !c.Config.DisableOpenAPI && !c.Config.DisableBearer && !c.Config.DisableOpenMCP
}

func (c *Console) MCPResources() []domain.MCPResource {
	return []domain.MCPResource{
		{Path: domain.KnowledgeResource, Name: "Dify Knowledge", Scopes: []string{"knowledge:read"}, Enabled: c.Config.KnowledgeFS && !c.Config.DisableKnowledgeMCP},
		{Path: domain.OpenAPIResource, Name: "Dify", Scopes: []string{"openapi:read", "openapi:write"}, Enabled: c.OpenMCPEnabled()},
	}
}

func (c *Console) DisconnectMCP(ctx context.Context, account, id string, resources []string) error {
	grant, err := uuid.Parse(id)
	if err != nil {
		return domain.ErrMCPConnection
	}
	digests, err := c.Accounts.RevokeMCPConnection(ctx, account, grant.String(), resources)
	if err != nil {
		return err
	}
	if err = c.Sessions.InvalidateOAuth(ctx, digests...); err != nil {
		slog.WarnContext(ctx, "OAuth cache invalidation failed after disconnect", "grant_id", grant.String())
	}
	slog.InfoContext(ctx, "MCP connection disconnected", "audit", true, "grant_id", grant.String(), "account_id", account)
	return nil
}
