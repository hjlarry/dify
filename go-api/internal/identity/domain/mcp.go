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

type KnowledgeConnection struct {
	Account, Tenant, Grant, Client, Kind string
	Controls                             []string
	Enabled                              bool
}

var (
	ErrKnowledgeToken     = Reject(401, "invalid_token", "The access token is invalid or expired")
	ErrKnowledgeAccessOff = Reject(403, "agent_access_disabled", "Agent access is turned off for this workspace")
)

type KnowledgeGrant struct {
	MCPConnection
	Account, AccountName, Email, Client, Kind, Hint string
	Controls                                        []string
}

type KnowledgeOwner struct {
	Account string
	Live    bool
}

var ErrKnowledgeGrant = Reject(404, "agent_grant_not_found", "Connection not found")

func (o KnowledgeOwner) CanEdit(account string) error {
	if o.Account != account {
		return Reject(403, "permission_denied", "Only the owner of a connection can change it")
	}
	if !o.Live {
		return ErrKnowledgeGrant
	}
	return nil
}
