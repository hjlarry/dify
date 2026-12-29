package httpclient

import (
	"context"
	"net/url"

	"github.com/langgenius/dify/go-api/internal/commercial"
)

func (e *enterpriseClient) resourceCall(ctx context.Context, t commercial.AccessTarget, method, suffix string, q url.Values, body, out any) error {
	if !e.rbacEnabled || t.Tenant == "" || t.Actor == "" || !resourceKind(t.Kind) {
		return errScope
	}
	if q == nil {
		q = url.Values{}
	}
	if t.Language != "" {
		q.Set("language", t.Language)
	}
	prefix := "/rbac/"
	if t.Resource == "" {
		prefix += "workspace/"
	} else {
		q.Set(t.Kind+"_id", t.Resource)
	}
	return e.rbac.request(ctx, method, prefix+t.Kind+"s/"+suffix, q, inner(t.Tenant, t.Actor), body, out)
}

func normalizeList[T any](in []T) []T {
	if in == nil {
		return []T{}
	}
	return in
}

func checkedAssignments(t commercial.AccessTarget, item *commercial.PolicyAssignments) error {
	if item.Policy != nil {
		if err := checkedPolicy(item.Policy, t.Tenant, t.Kind); err != nil {
			return err
		}
	}
	item.Roles = normalizeList(item.Roles)
	item.Accounts = normalizeList(item.Accounts)
	return nil
}

func (e *enterpriseClient) AccessMatrix(ctx context.Context, t commercial.AccessTarget, q commercial.RoleQuery) (commercial.AccessMatrix, error) {
	var out struct {
		commercial.AccessMatrix
		Kind     string `json:"resource_type"`
		Resource string `json:"resource_id"`
		App      string `json:"app_id"`
		Dataset  string `json:"dataset_id"`
		Agent    string `json:"agent_id"`
	}
	if err := e.resourceCall(ctx, t, "GET", "access-policy", roleParams(q), nil, &out); err != nil {
		return commercial.AccessMatrix{}, err
	}
	if out.Kind != "" && out.Kind != t.Kind {
		return commercial.AccessMatrix{}, errResponse
	}
	for _, id := range []string{out.Resource, out.App, out.Dataset, out.Agent} {
		if id != "" && id != t.Resource {
			return commercial.AccessMatrix{}, errResponse
		}
	}
	out.Items = normalizeList(out.Items)
	for i := range out.Items {
		if err := checkedAssignments(t, &out.Items[i]); err != nil {
			return commercial.AccessMatrix{}, err
		}
	}
	return out.AccessMatrix, nil
}

func bindingMatches(b commercial.PolicyBinding, t commercial.AccessTarget, policy string) bool {
	return b.ID != "" && (b.Tenant == "" || b.Tenant == t.Tenant) && b.Kind == t.Kind && b.Policy == policy && b.Resource == t.Resource
}

func (e *enterpriseClient) PolicyMembers(ctx context.Context, t commercial.AccessTarget, policy string) (commercial.PolicyMembers, error) {
	var out commercial.PolicyMembers
	if policy == "" {
		return out, errScope
	}
	if err := e.resourceCall(ctx, t, "GET", "access-policy/member-bindings", url.Values{"policy_id": {policy}}, nil, &out); err != nil {
		return commercial.PolicyMembers{}, err
	}
	out.Data = normalizeList(out.Data)
	for _, b := range out.Data {
		if b.Account == "" || !bindingMatches(b.PolicyBinding, t, policy) {
			return commercial.PolicyMembers{}, errResponse
		}
	}
	return out, nil
}

func (e *enterpriseClient) PolicyRoles(ctx context.Context, t commercial.AccessTarget, policy string) (commercial.PolicyRoles, error) {
	var out commercial.PolicyRoles
	if policy == "" {
		return out, errScope
	}
	if err := e.resourceCall(ctx, t, "GET", "access-policy/role-bindings", url.Values{"policy_id": {policy}}, nil, &out); err != nil {
		return commercial.PolicyRoles{}, err
	}
	out.Data = normalizeList(out.Data)
	for _, b := range out.Data {
		if b.Role == "" || !bindingMatches(b.PolicyBinding, t, policy) {
			return commercial.PolicyRoles{}, errResponse
		}
	}
	return out, nil
}

func (e *enterpriseClient) ReplaceWorkspaceBindings(ctx context.Context, t commercial.AccessTarget, policy string, v commercial.BindingReplacement) (commercial.PolicyAssignments, error) {
	var out commercial.PolicyAssignments
	if t.Resource != "" || policy == "" {
		return out, errScope
	}
	v.Accounts = normalizeList(v.Accounts)
	v.Roles = normalizeList(v.Roles)
	if err := e.resourceCall(ctx, t, "PUT", "access-policy/bindings", url.Values{"policy_id": {policy}}, v, &out); err != nil {
		return commercial.PolicyAssignments{}, err
	}
	if checkedAssignments(t, &out) != nil || out.Policy == nil || out.Policy.ID != policy {
		return commercial.PolicyAssignments{}, errResponse
	}
	return out, nil
}

func (e *enterpriseClient) RemoveResourceMembers(ctx context.Context, t commercial.AccessTarget, policy string, accounts []string) error {
	if t.Resource == "" || policy == "" {
		return errScope
	}
	return e.resourceCall(ctx, t, "DELETE", "access-policy/member-bindings", url.Values{"policy_id": {policy}}, map[string][]string{"account_ids": normalizeList(accounts)}, &struct{}{})
}

func (e *enterpriseClient) SetBindingLock(ctx context.Context, tenant, actor, id string, locked bool, lang string) (commercial.BindingState, error) {
	var out commercial.BindingState
	if !e.rbacEnabled || tenant == "" || actor == "" || id == "" {
		return out, errScope
	}
	path := "/rbac/access-policy-bindings/"
	if locked {
		path += "lock"
	} else {
		path += "unlock"
	}
	q := roleParams(commercial.RoleQuery{Language: lang})
	if err := e.rbac.request(ctx, "PUT", path, q, inner(tenant, actor), map[string]string{"binding_id": id}, &out); err != nil {
		return commercial.BindingState{}, err
	}
	if out.ID != id || out.Locked != locked {
		return commercial.BindingState{}, errResponse
	}
	return out, nil
}
