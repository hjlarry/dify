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

func (c *Console) DisconnectMCP(ctx context.Context, account, id string, resource domain.MCPResource) error {
	grant, err := uuid.Parse(id)
	if err != nil {
		return domain.ErrMCPConnection
	}
	digests, err := c.Accounts.RevokeMCPConnection(ctx, account, grant.String(), resource.Paths())
	if err != nil {
		return err
	}
	if err = c.Sessions.InvalidateOAuth(ctx, digests...); err != nil {
		slog.WarnContext(ctx, "OAuth cache invalidation failed after disconnect", "grant_id", grant.String())
	}
	auditMCPRevoked(ctx, resource.Path, grant.String(), "disconnected")
	return nil
}

// Both URL aliases identify the same knowledge service in the audit stream.
func mcpAuditPrefix(resource string) string {
	if resource == domain.KnowledgeResource || resource == domain.OriginalKnowledgeResource {
		return "knowledge_agent."
	}
	return "openapi_mcp."
}

func auditMCPCreated(ctx context.Context, resource, grant, account string, tenant *string, kind string) {
	slog.InfoContext(ctx, mcpAuditPrefix(resource)+"grant_created", "audit", true, "grant_id", grant,
		"account_id", account, "tenant_id", tenant, "kind", kind)
}

func auditMCPRevoked(ctx context.Context, resource, grant, reason string) {
	slog.InfoContext(ctx, mcpAuditPrefix(resource)+"grant_revoked", "audit", true, "grant_id", grant, "reason", reason)
}
