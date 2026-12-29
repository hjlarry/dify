package httpclient

import (
	"context"
	"net/url"
	"strconv"

	"github.com/langgenius/dify/go-api/internal/commercial"
)

func (e *enterpriseClient) PermissionCatalog(ctx context.Context, tenant, actor, kind, language string, billing bool) (commercial.PermissionCatalog, error) {
	var out commercial.PermissionCatalog
	if !e.rbacEnabled || tenant == "" || actor == "" || kind != "" && !resourceKind(kind) {
		return out, errScope
	}
	path := "/rbac/role-permissions/catalog"
	q := roleParams(commercial.RoleQuery{Language: language})
	if kind != "" {
		path += "/" + kind
	} else {
		q.Set("billing_enabled", strconv.FormatBool(billing))
	}
	if err := e.rbac.request(ctx, "GET", path, q, inner(tenant, actor), nil, &out); err != nil {
		return commercial.PermissionCatalog{}, err
	}
	if out.Groups == nil {
		out.Groups = []commercial.PermissionGroup{}
	}
	for i, g := range out.Groups {
		if g.Key == "" || g.Name == "" {
			return commercial.PermissionCatalog{}, errResponse
		}
		if g.Permissions == nil {
			out.Groups[i].Permissions = []commercial.PermissionItem{}
		}
		for _, item := range g.Permissions {
			if item.Key == "" || item.Name == "" {
				return commercial.PermissionCatalog{}, errResponse
			}
		}
	}
	return out, nil
}

func (e *enterpriseClient) roleItem(ctx context.Context, tenant, actor, id, method, path string, q url.Values, body any) (commercial.RBACRole, error) {
	var out commercial.RBACRole
	if !e.rbacEnabled || tenant == "" || actor == "" || id == "" && path != "/rbac/roles" {
		return out, errScope
	}
	if id != "" {
		q.Set("id", id)
	}
	if err := e.rbac.request(ctx, method, path, q, inner(tenant, actor), body, &out); err != nil {
		return commercial.RBACRole{}, err
	}
	if path == "/rbac/roles/item" && out.ID != id {
		return commercial.RBACRole{}, errResponse
	}
	roles, err := checkedRoles(tenant, []commercial.RBACRole{out})
	if err != nil {
		return commercial.RBACRole{}, err
	}
	return roles[0], nil
}

func (e *enterpriseClient) WorkspaceRole(ctx context.Context, tenant, actor, id, language string, billing bool) (commercial.RBACRole, error) {
	q := roleParams(commercial.RoleQuery{Language: language, Billing: &billing})
	return e.roleItem(ctx, tenant, actor, id, "GET", "/rbac/roles/item", q, nil)
}
func (e *enterpriseClient) SaveRole(ctx context.Context, tenant, actor, id, language string, values commercial.RoleMutation) (commercial.RBACRole, error) {
	method, path := "POST", "/rbac/roles"
	if id != "" {
		method, path = "PUT", "/rbac/roles/item"
	}
	values.Type = "workspace"
	if values.Keys == nil {
		values.Keys = []string{}
	}
	return e.roleItem(ctx, tenant, actor, id, method, path, roleParams(commercial.RoleQuery{Language: language}), values)
}
func (e *enterpriseClient) CopyRole(ctx context.Context, tenant, actor, id, language string, withMembers bool) (commercial.RBACRole, error) {
	return e.roleItem(ctx, tenant, actor, id, "POST", "/rbac/roles/copy", roleParams(commercial.RoleQuery{Language: language}), map[string]bool{"copy_member": withMembers})
}
func (e *enterpriseClient) DeleteRole(ctx context.Context, tenant, actor, id, language string) error {
	if !e.rbacEnabled || tenant == "" || actor == "" || id == "" {
		return errScope
	}
	q := roleParams(commercial.RoleQuery{Language: language})
	q.Set("id", id)
	return e.rbac.request(ctx, "DELETE", "/rbac/roles/item", q, inner(tenant, actor), nil, &struct{}{})
}
func (e *enterpriseClient) RoleMembers(ctx context.Context, tenant, id string, query commercial.RoleQuery) (commercial.RoleMembers, error) {
	var out commercial.RoleMembers
	if !e.rbacEnabled || tenant == "" || id == "" {
		return out, errScope
	}
	q := roleParams(query)
	q.Set("role_id", id)
	var result struct {
		commercial.RoleMembers
		Role string `json:"role_id"`
	}
	if err := e.rbac.request(ctx, "GET", "/rbac/roles/members", q, inner(tenant, ""), nil, &result); err != nil {
		return commercial.RoleMembers{}, err
	}
	if result.Role != "" && result.Role != id {
		return out, errResponse
	}
	out = result.RoleMembers
	if out.Data == nil {
		out.Data = []commercial.RoleMember{}
	}
	return out, nil
}
