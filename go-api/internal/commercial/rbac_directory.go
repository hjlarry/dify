package commercial

import "context"

type RoleMutation struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Keys        []string `json:"permission_keys"`
	Type        string   `json:"type"`
}

type RoleMember struct {
	ID   string `json:"account_id"`
	Name string `json:"account_name"`
}

type RoleMembers struct {
	Data       []RoleMember `json:"data"`
	Pagination *RBACPage    `json:"pagination"`
}

type PermissionItem struct {
	Key         string `json:"key"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

type PermissionGroup struct {
	Key         string           `json:"group_key"`
	Name        string           `json:"group_name"`
	Description string           `json:"description"`
	Permissions []PermissionItem `json:"permissions"`
}

type PermissionCatalog struct {
	Groups []PermissionGroup `json:"groups"`
}

type RoleDirectory interface {
	PermissionCatalog(ctx context.Context, tenant, actor, kind, language string, billing bool) (PermissionCatalog, error)
	WorkspaceRole(ctx context.Context, tenant, actor, id, language string, billing bool) (RBACRole, error)
	SaveRole(ctx context.Context, tenant, actor, id, language string, values RoleMutation) (RBACRole, error)
	CopyRole(ctx context.Context, tenant, actor, id, language string, copyMembers bool) (RBACRole, error)
	DeleteRole(ctx context.Context, tenant, actor, id, language string) error
	RoleMembers(ctx context.Context, tenant, id string, q RoleQuery) (RoleMembers, error)
}

func (CommunityPorts) PermissionCatalog(context.Context, string, string, string, string, bool) (PermissionCatalog, error) {
	return PermissionCatalog{}, ErrRBACUnavailable
}
func (CommunityPorts) WorkspaceRole(context.Context, string, string, string, string, bool) (RBACRole, error) {
	return RBACRole{}, ErrRBACUnavailable
}
func (CommunityPorts) SaveRole(context.Context, string, string, string, string, RoleMutation) (RBACRole, error) {
	return RBACRole{}, ErrRBACUnavailable
}
func (CommunityPorts) CopyRole(context.Context, string, string, string, string, bool) (RBACRole, error) {
	return RBACRole{}, ErrRBACUnavailable
}
func (CommunityPorts) DeleteRole(context.Context, string, string, string, string) error {
	return ErrRBACUnavailable
}
func (CommunityPorts) RoleMembers(context.Context, string, string, RoleQuery) (RoleMembers, error) {
	return RoleMembers{}, ErrRBACUnavailable
}
