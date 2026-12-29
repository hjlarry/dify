package domain

import (
	"context"
	"encoding/json"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
)

var (
	ErrServerConflict = identity.Reject(409, "conflict", "MCP server already exists for this app")
	ErrServerMissing  = identity.Reject(404, "not_found", "MCP server not found")
)

type MCPServers interface {
	MCPServer(context.Context, Scope) (*MCPServer, error)
	SaveMCP(context.Context, Scope, ServerUpdate) (MCPServer, error)
	RefreshMCP(context.Context, Scope) (MCPServer, error)
}

type MCPServer struct {
	ID          string          `json:"id"`
	Name        string          `json:"name"`
	Code        string          `json:"server_code"`
	Description string          `json:"description"`
	Status      string          `json:"status"`
	Parameters  json.RawMessage `json:"parameters"`
	Created     int64           `json:"created_at"`
	Updated     int64           `json:"updated_at"`
}

type ServerUpdate struct {
	ID, Description, Status string
	Parameters              map[string]any
}
