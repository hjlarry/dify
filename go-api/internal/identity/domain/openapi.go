package domain

import (
	"context"
	"time"
)

var (
	ErrGrantScope     = Reject(403, "forbidden", "insufficient_scope")
	ErrBearerInvalid  = Reject(401, "unauthorized", "invalid bearer")
	ErrOpenApp        = Reject(404, "not_found", "app not found")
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

type OpenAppTarget struct {
	ServiceSubject
	AgentID, Maintainer, Description, TenantStatus string
	UpdatedAt                                      *time.Time
	Enabled                                        bool
}

type OpenStore interface {
	OpenApp(ctx context.Context, app string) (OpenAppTarget, error)
	OpenMemberships(ctx context.Context, account string) ([]Workspace, error)
	OpenWorkspace(ctx context.Context, account, tenant string) (Workspace, error)
	OpenKey(ctx context.Context, secret string) (OpenKey, error)
	AuthorizeKey(ctx context.Context, key OpenKey, workspace, app string) (OpenResourceGrant, error)
}

// OpenCaller is independent of browser cookies. A key has no account and
// cannot inherit the permissions of the workspace owner.
type OpenCaller struct {
	Account, Token string
	Personal       *PersonalGrant
	Key            *OpenKey
	Resource       *OpenResourceGrant
	OAuth          *OAuthBearer
	Workspace      *Workspace
}

func (c OpenCaller) External() bool { return c.OAuth != nil && c.Account == "" }

type OpenPolicy struct {
	Personal, Resource, Grant, Workspace, AppDiscovery, External bool
}

type BearerLimit struct{ RetryAfter int }

func (BearerLimit) Error() string {
	return "This user has exceeded an allotted request count. Try again later."
}
