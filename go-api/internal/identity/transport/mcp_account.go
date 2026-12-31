package transport

import (
	"net/http"
	"time"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

const mcpAccountPath = prefix + "account/mcp-server"

func (c Console) mcpServer(w http.ResponseWriter, r *http.Request, _ string) {
	httpserver.WriteJSON(w, 200, map[string]any{"mcp_enabled": c.Auth.OpenMCPEnabled(), "mcp_url": c.mcpURLs(r).issuer + domain.OpenAPIResource})
}

// Disabling new sign-ins must not hide previous connections from the owner.
func (c Console) mcpConnections(w http.ResponseWriter, r *http.Request, account string) {
	resource := domain.MCPResource{Path: domain.OpenAPIResource}
	if r.Method == http.MethodDelete {
		if err := c.Auth.DisconnectMCP(r.Context(), account, r.PathValue("grant_id"), resource); err != nil {
			WriteError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	rows, err := c.Auth.Accounts.MCPConnections(r.Context(), account, resource.Paths())
	if err != nil {
		WriteError(w, err)
		return
	}
	items := make([]map[string]any, len(rows))
	for i, row := range rows {
		var workspace any
		if row.Workspace != "" {
			workspace = row.Workspace
		}
		items[i] = map[string]any{"id": row.ID, "name": row.Name, "workspace_id": workspace, "scopes": row.Scopes, "created_at": utcISO(row.CreatedAt), "expires_at": optionalISO(row.ExpiresAt), "last_used_at": optionalISO(row.LastUsedAt)}
	}
	httpserver.WriteJSON(w, 200, map[string]any{"data": items, "limit": domain.MCPSignInLimit})
}

func optionalISO(t *time.Time) any {
	if t == nil {
		return nil
	}
	return utcISO(*t)
}
