package commercial

import (
	"context"
	"errors"
)

type RBACRole struct {
	ID          string   `json:"id"`
	Tenant      *string  `json:"tenant_id"`
	Type        string   `json:"type"`
	Category    string   `json:"category"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Builtin     bool     `json:"is_builtin"`
	Keys        []string `json:"permission_keys"`
	Tag         string   `json:"role_tag"`
}

func (r RBACRole) System() bool { return r.Builtin && r.Category == "global_system_default" }

type RBACPage struct {
	Total int `json:"total_count"`
	Limit int `json:"per_page"`
	Page  int `json:"current_page"`
	Pages int `json:"total_pages"`
}

type RoleList struct {
	Data       []RBACRole `json:"data"`
	Pagination *RBACPage  `json:"pagination"`
}

type RoleQuery struct {
	Page, Limit  int
	Reverse      *bool
	IncludeOwner *int
	Billing      *bool
	Language     string
}

type BoundRoles struct {
	Account string     `json:"account_id"`
	Roles   []RBACRole `json:"roles"`
}

type RoleBindings interface {
	WorkspaceRoles(ctx context.Context, tenant, actor string, q RoleQuery) (RoleList, error)
	BatchBoundRoles(ctx context.Context, tenant, actor string, targets []string) (map[string][]RBACRole, error)
	BoundRoles(ctx context.Context, tenant, actor, target, language string) (BoundRoles, error)
	ReplaceRoles(ctx context.Context, tenant, actor, target, language string, ids []string) (BoundRoles, error)
	DeleteBindings(ctx context.Context, tenant, member string) error
}

var ErrRBACUnavailable = errors.New("workspace role service unavailable")

func (CommunityPorts) WorkspaceRoles(context.Context, string, string, RoleQuery) (RoleList, error) {
	return RoleList{}, ErrRBACUnavailable
}
func (CommunityPorts) BatchBoundRoles(context.Context, string, string, []string) (map[string][]RBACRole, error) {
	return nil, ErrRBACUnavailable
}
func (CommunityPorts) BoundRoles(context.Context, string, string, string, string) (BoundRoles, error) {
	return BoundRoles{}, ErrRBACUnavailable
}
func (CommunityPorts) ReplaceRoles(context.Context, string, string, string, string, []string) (BoundRoles, error) {
	return BoundRoles{}, ErrRBACUnavailable
}
func (CommunityPorts) DeleteBindings(context.Context, string, string) error {
	return ErrRBACUnavailable
}

type WorkspacePolicy struct {
	Tenant        string `json:"workspaceId"`
	AllowInvite   bool   `json:"allowMemberInvite"`
	AllowTransfer bool   `json:"allowOwnerTransfer"`
}

func (CommunityPorts) WorkspacePolicy(_ context.Context, tenant string) (WorkspacePolicy, error) {
	return WorkspacePolicy{Tenant: tenant, AllowInvite: true, AllowTransfer: true}, nil
}
