package domain

import (
	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/commercial"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"slices"
)

var (
	ErrRetrievalRate = identity.Reject(403, "forbidden", "Sorry, you have reached the knowledge base request rate limit of your subscription.")
	ErrMissing       = identity.Reject(404, "not_found", "Dataset not found")
	ErrForbidden     = identity.Reject(403, "forbidden", "You do not have permission to access this dataset")
	ErrScope         = identity.Reject(403, "forbidden", "The API key is not authorized to access this knowledge base.")
	ErrResourceScope = identity.Reject(403, "forbidden", "The resource access token is not authorized to access this knowledge base.")
	ErrDisabled      = identity.Reject(403, "forbidden", "Dataset api access is not enabled.")
	ErrKeyLimit      = identity.Reject(400, "max_keys_exceeded", "Cannot create more than 10 API keys for this resource type.")
	ErrKeyMissing    = identity.Reject(404, "not_found", "API key not found.")
)

func Invalid(message string) error { return identity.Reject(400, "invalid_param", message) }

// Scope is derived exclusively from the authenticated account or stored key.
// Resource tokens always carry a closed set of grants, even when empty.
type Scope struct {
	Preview, IncludeOwn bool
	// Workspace OpenAPI acts as the authenticated account, even when
	// documents are attributed to the API and returned with API fields.
	OpenAPI                        bool
	Tenant, Account, Role, Dataset string
	Credential                     string
	Resource                       bool
	Grants                         []string
	RBAC                           bool
	Permissions                    commercial.ResourcePermissions
}

func (s Scope) Service() bool { return s.Credential != "" }
func (s Scope) Check(permission, maintainer string, granted, enabled bool) error {
	if s.Service() {
		if s.Resource && !slices.Contains(s.Grants, s.Dataset) {
			return ErrResourceScope
		}
		if !enabled {
			return ErrDisabled
		}
		return nil
	}
	if s.RBAC || s.Role == "owner" || s.Account == maintainer || permission == "all_team_members" || permission == "partial_members" && granted {
		return nil
	}
	return ErrForbidden
}

type KeyBindings struct {
	Datasets []string `json:"dataset_ids"`
	Spaces   []string `json:"knowledge_space_ids"`
}
type Key struct {
	KeyBindings
	ID      string `json:"id"`
	Type    string `json:"type"`
	Token   string `json:"token"`
	Created int64  `json:"created_at"`
	Used    *int64 `json:"last_used_at"`
}

func UniqueIDs(ids []string) ([]string, error) {
	out := make([]string, 0, len(ids))
	seen := map[string]bool{}
	for _, id := range ids {
		u, err := uuid.Parse(id)
		if err != nil {
			return nil, Invalid("Invalid resource ID.")
		}
		id = u.String()
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out, nil
}
func (b KeyBindings) Only(dataset string) bool {
	return dataset == "" || len(b.Spaces) == 0 && len(b.Datasets) == 1 && b.Datasets[0] == dataset
}
