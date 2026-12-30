package domain

import "time"

var ErrMCPConnection = Reject(404, "connection_not_found", "Connection not found")

type MCPConnection struct {
	ID, Name, Workspace   string
	Scopes                []string
	CreatedAt             time.Time
	ExpiresAt, LastUsedAt *time.Time
}

const (
	KnowledgeResource         = "/openapi/v1/mcp/knowledge"
	OriginalKnowledgeResource = "/mcp/knowledge"
	MCPSignInLimit            = 50
)

type MCPResource struct {
	Path, Name string
	Scopes     []string
	Enabled    bool
}

func (r MCPResource) Matches(path string) bool {
	return path == r.Path || r.Path == KnowledgeResource && path == OriginalKnowledgeResource
}

type MCPKnowledgeChoice struct {
	ID      string
	Enabled bool
}

type MCPConsentError struct {
	*Rejection
	Details map[string]any
}

func (r MCPResource) Paths() []string {
	if r.Path == KnowledgeResource {
		return []string{KnowledgeResource, OriginalKnowledgeResource}
	}
	return []string{r.Path}
}
