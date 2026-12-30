package domain

import (
	"slices"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/commercial"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
)

var (
	ErrSourceKind        = identity.Reject(400, "invalid_param", "Source selection kind cannot be changed")
	ErrPreviewSource     = identity.Reject(400, "invalid_param", "KnowledgeFS crawl preview workflow does not belong to this Source")
	ErrProductCredential = identity.Reject(401, "knowledge_fs_invalid_credential", "Invalid Agent Knowledge Base service credential.")
	ErrProductSpace      = identity.Reject(404, "knowledge_fs_space_not_found", "Agent Knowledge Base was not found.")
	ErrProductAccess     = identity.Reject(403, "knowledge_fs_access_denied", "Agent Knowledge Base operation is not allowed.")
	ErrProductRejected   = identity.Reject(422, "knowledge_fs_request_rejected", "Agent Knowledge Base request was rejected.")
	ErrProductRequest    = identity.Reject(400, "knowledge_fs_invalid_request", "Agent Knowledge Base request is invalid.")
	ErrProductConflict   = identity.Reject(409, "knowledge_fs_conflict", "Agent Knowledge Base operation conflicts with the current resource state.")
	ErrProductOperation  = identity.Reject(503, "knowledge_fs_operation_unavailable", "Agent Knowledge Base operation is not available.")
	ErrProductTags       = identity.Reject(422, "unprocessable_entity", "Every tag must exist in the current workspace and have type knowledge")
)

type SpaceSubject struct {
	Tenant, Account, Control string
	Permissions              []commercial.SpacePermission
}

// The role is resolved from Dify's current owner, visibility and active grants.
// Enterprise permission points can only narrow that role.
func SpacePermissions(role string, keys []commercial.SpacePermission) []commercial.SpacePermission {
	result := make([]commercial.SpacePermission, 0, len(keys))
	for _, p := range keys {
		allowed := false
		switch p {
		case commercial.SpaceRead, commercial.SpaceQuery:
			allowed = role == "owner" || role == "editor" || role == "viewer"
		case commercial.SpaceEdit, commercial.SpaceWriteDocument:
			allowed = role == "owner" || role == "editor"
		case commercial.SpaceConfigure, commercial.SpaceDelete:
			allowed = role == "owner"
		}
		if allowed {
			result = append(result, p)
		}
	}
	return result
}

func (a SpaceSubject) Authorize(role string, required commercial.SpacePermission) error {
	effective := SpacePermissions(role, a.Permissions)
	if slices.Contains(effective, required) {
		return nil
	}
	if slices.Contains(effective, commercial.SpaceRead) {
		return ErrProductAccess
	}
	return ErrProductSpace
}

type SpaceMember struct {
	Account  string `json:"account_id"`
	Role     string `json:"role"`
	Status   string `json:"status"`
	Revision int64  `json:"revision"`
}

func ValidateMembers(owner string, members []SpaceMember) error {
	if len(members) > 1000 {
		return ErrProductRequest
	}
	seen := map[string]bool{owner: true}
	for _, m := range members {
		id, err := uuid.Parse(m.Account)
		if err != nil || id.String() != m.Account || seen[m.Account] || !slices.Contains([]string{"viewer", "editor", "owner"}, m.Role) {
			return ErrProductRequest
		}
		seen[m.Account] = true
	}
	return nil
}

type SpaceChannels struct {
	Service  bool `json:"service_api_enabled"`
	Agent    bool `json:"agent_enabled"`
	Workflow bool `json:"workflow_enabled"`
	MCP      bool `json:"mcp_enabled"`
}
type SpaceExternalAccess struct {
	SpaceChannels
	Personal bool  `json:"personal_agent_enabled"`
	Revision int64 `json:"revision"`
}
type SpaceExternalChange struct {
	SpaceChannels
	Personal *bool
}

// Changes to personal agents affect future reads. Other channels also
// invalidate existing capabilities through the external access epoch.
func (p SpaceExternalAccess) Apply(change SpaceExternalChange) (SpaceExternalAccess, []string) {
	next := p
	next.SpaceChannels = change.SpaceChannels
	if change.Personal != nil {
		next.Personal = *change.Personal
	}
	if next != p {
		next.Revision++
	}
	var disabled []string
	if p.Service && !next.Service {
		disabled = append(disabled, "service")
	}
	if p.Agent && !next.Agent {
		disabled = append(disabled, "agent")
	}
	if p.Workflow && !next.Workflow {
		disabled = append(disabled, "workflow")
	}
	if p.MCP && !next.MCP {
		disabled = append(disabled, "mcp")
	}
	return next, disabled
}

type SpaceTag struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Type string `json:"type"`
}

type SpaceAppBindingChange struct {
	App, Channel string
	Revoke       bool
}

type SpaceAppBinding struct {
	ID       string `json:"id"`
	App      string `json:"app_id"`
	Channel  string `json:"caller_kind"`
	Status   string `json:"status"`
	Revision int64  `json:"revision"`
}
