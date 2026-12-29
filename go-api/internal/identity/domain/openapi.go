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
	OpenEndUser(ctx context.Context, tenant, app, session string) (string, error)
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
	App            *OpenAppTarget
}

// TransferOwner follows the authenticated login across workspaces.
func (c OpenCaller) TransferOwner() string {
	if c.Account != "" {
		return c.Account
	}
	return c.Token
}

func (c OpenCaller) External() bool { return c.OAuth != nil && c.Account == "" }

type OpenAppAction uint8

const (
	DescribeApp OpenAppAction = iota + 1
	RunApp
	AccountApp // resource-scoped, authenticated account with operation-specific permissions
	JobApp
	AuthorApp // workspace-scoped draft and version operations require an enabled API
	ManageApp
)

var (
	ErrOpenAPIDisabled  = Reject(403, "service_api_disabled", "This app's Service API is turned off.")
	ErrPrivateApp       = Reject(403, "private_app_access_denied", "Neither this login's workspace permissions nor the app's web access let it use this app.")
	ErrAppAccessUnknown = Reject(503, "unknown", "Your access to the app could not be checked. Please try again later.")
)

type OpenPolicy struct {
	Skills                                                       bool // Requires the workspace skills feature before membership checks.
	WriteGrant                                                   bool // Some read operations reveal credentials.
	App                                                          OpenAppAction
	Personal, Resource, Grant, Workspace, AppDiscovery, External bool
}

type BearerLimit struct{ RetryAfter int }

func (BearerLimit) Error() string {
	return "This user has exceeded an allotted request count. Try again later."
}
