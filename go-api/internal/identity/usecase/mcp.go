package usecase

import "github.com/langgenius/dify/go-api/internal/identity/domain"

func (c *Console) OpenMCPEnabled() bool {
	return !c.Config.DisableOpenAPI && !c.Config.DisableBearer && !c.Config.DisableOpenMCP
}

func (c *Console) MCPResources() []domain.MCPResource {
	return []domain.MCPResource{
		{Path: domain.KnowledgeResource, Name: "Dify Knowledge", Scopes: []string{"knowledge:read"}, Enabled: c.Config.KnowledgeFS && !c.Config.DisableKnowledgeMCP},
		{Path: domain.OpenAPIResource, Name: "Dify", Scopes: []string{"openapi:read", "openapi:write"}, Enabled: c.OpenMCPEnabled()},
	}
}
