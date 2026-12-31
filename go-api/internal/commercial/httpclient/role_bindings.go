package httpclient

import (
	"context"
	"encoding/json"
	"net/url"
	"strconv"

	"github.com/langgenius/dify/go-api/internal/commercial"
)

func roleParams(q commercial.RoleQuery) url.Values {
	p := url.Values{}
	if q.Page > 0 {
		p.Set("page_number", strconv.Itoa(q.Page))
	}
	if q.Limit > 0 {
		p.Set("results_per_page", strconv.Itoa(q.Limit))
	}
	if q.Reverse != nil {
		p.Set("reverse", strconv.FormatBool(*q.Reverse))
	}
	if q.IncludeOwner != nil {
		p.Set("include_owner", strconv.Itoa(*q.IncludeOwner))
	}
	if q.Billing != nil {
		p.Set("billing_enabled", strconv.FormatBool(*q.Billing))
	}
	if q.Language != "" {
		p.Set("language", q.Language)
	}
	return p
}

func checkedRoles(tenant string, roles []commercial.RBACRole) ([]commercial.RBACRole, error) {
	if roles == nil {
		roles = []commercial.RBACRole{}
	}
	for i, r := range roles {
		if r.ID == "" || r.Name == "" || r.Tenant != nil && *r.Tenant != "" && *r.Tenant != tenant {
			return nil, errResponse
		}
		if r.Keys == nil {
			roles[i].Keys = []string{}
		}
	}
	return roles, nil
}

func (e *enterpriseClient) WorkspaceRoles(ctx context.Context, tenant, actor string, q commercial.RoleQuery) (commercial.RoleList, error) {
	var out commercial.RoleList
	if !e.rbacEnabled || tenant == "" || actor == "" {
		return out, errScope
	}
	params := roleParams(q)
	params.Set("dataset_operator_enabled", strconv.FormatBool(e.datasetOperators))
	if err := e.rbac.request(ctx, "GET", "/rbac/roles", params, inner(tenant, actor), nil, &out); err != nil {
		return commercial.RoleList{}, err
	}
	var err error
	out.Data, err = checkedRoles(tenant, out.Data)
	return out, err
}

func (e *enterpriseClient) BoundRoles(ctx context.Context, tenant, actor, target, language string) (commercial.BoundRoles, error) {
	return e.memberRoleRequest(ctx, "GET", tenant, actor, target, language, nil)
}

func (e *enterpriseClient) ReplaceRoles(ctx context.Context, tenant, actor, target, language string, ids []string) (commercial.BoundRoles, error) {
	if ids == nil {
		ids = []string{}
	}
	return e.memberRoleRequest(ctx, "PUT", tenant, actor, target, language, map[string][]string{"role_ids": ids})
}

func (e *enterpriseClient) memberRoleRequest(ctx context.Context, method, tenant, actor, target, language string, body any) (commercial.BoundRoles, error) {
	var out commercial.BoundRoles
	if !e.rbacEnabled || tenant == "" || actor == "" || target == "" {
		return out, errScope
	}
	params := url.Values{"account_id": {target}}
	if language != "" {
		params.Set("language", language)
	}
	if err := e.rbac.request(ctx, method, "/rbac/members/rbac-roles", params, inner(tenant, actor), body, &out); err != nil {
		return commercial.BoundRoles{}, err
	}
	if out.Account != target {
		return commercial.BoundRoles{}, errResponse
	}
	var err error
	out.Roles, err = checkedRoles(tenant, out.Roles)
	return out, err
}

func (e *enterpriseClient) DeleteBindings(ctx context.Context, tenant, member string) error {
	if !e.rbacEnabled || tenant == "" || member == "" {
		return errScope
	}
	var out json.RawMessage
	return e.rbac.request(ctx, "DELETE", "/rbac/members/rbac-bindings", url.Values{"account_id": {member}}, inner(tenant, member), nil, &out)
}

func (e *enterpriseClient) BatchBoundRoles(ctx context.Context, tenant, actor string, targets []string) (map[string][]commercial.RBACRole, error) {
	if !e.rbacEnabled || tenant == "" || actor == "" || len(targets) == 0 {
		return nil, errScope
	}
	expected := make(map[string]bool, len(targets))
	for _, id := range targets {
		if id == "" || expected[id] {
			return nil, errScope
		}
		expected[id] = true
	}
	var out map[string][]commercial.RBACRole
	err := e.rbac.request(ctx, "POST", "/rbac/members/rbac-roles/batch", nil, inner(tenant, actor), map[string][]string{"member_ids": targets}, &out)
	if err != nil {
		return nil, err
	}
	// Missing results are ambiguous. Never turn an incomplete remote read
	// into permission replacements for the missing accounts.
	if len(out) != len(expected) {
		return nil, errResponse
	}
	for member, roles := range out {
		if !expected[member] {
			return nil, errResponse
		}
		if out[member], err = checkedRoles(tenant, roles); err != nil {
			return nil, err
		}
	}
	return out, nil
}
