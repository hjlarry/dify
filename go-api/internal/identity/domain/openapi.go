package domain

import "context"

var (
	ErrBearerInvalid  = Reject(401, "unauthorized", "invalid bearer")
	ErrOpenKeyInvalid = Reject(401, "unauthorized", "invalid_bearer")
	ErrOpenWorkspace  = Reject(404, "not_found", "workspace not found")
	ErrOpenResource   = Reject(403, "forbidden", "resource_not_authorized")
)

// A key can be recognized before the route permits its subject type.
// Re-read its current bindings at authorization time, before recording usage.
type OpenKey struct{ Tenant, Token string }

type OpenResourceGrant struct {
	Workspace Workspace
	Apps      []string
}

type OpenStore interface {
	OpenMemberships(ctx context.Context, account string) ([]Workspace, error)
	OpenWorkspace(ctx context.Context, account, tenant string) (Workspace, error)
	OpenKey(ctx context.Context, secret string) (OpenKey, error)
	AuthorizeKey(ctx context.Context, key OpenKey, workspace, app string) (OpenResourceGrant, error)
}
