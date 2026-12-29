package httpclient

import (
	"context"
	"net/url"

	"github.com/langgenius/dify/go-api/internal/commercial"
)

func (e *enterpriseClient) accessPolicyCall(ctx context.Context, tenant, actor, method, path string, q url.Values, body, out any) error {
	if !e.rbacEnabled || tenant == "" || actor == "" {
		return errScope
	}
	return e.rbac.request(ctx, method, "/rbac/access-policies"+path, q, inner(tenant, actor), body, out)
}

func checkedPolicy(p *commercial.AccessPolicy, tenant, kind string) error {
	if p.ID == "" || p.Name == "" || !resourceKind(p.Kind) || p.Tenant != "" && p.Tenant != tenant || kind != "" && p.Kind != kind {
		return errResponse
	}
	if p.Permissions == nil {
		p.Permissions = []string{}
	}
	return nil
}

func (e *enterpriseClient) AccessPolicies(ctx context.Context, tenant, actor, kind string, options commercial.RoleQuery) (commercial.PolicyList, error) {
	var out commercial.PolicyList
	q := roleParams(options)
	if kind != "" {
		q.Set("resource_type", kind)
	}
	if err := e.accessPolicyCall(ctx, tenant, actor, "GET", "", q, nil, &out); err != nil {
		return commercial.PolicyList{}, err
	}
	if out.Data == nil {
		out.Data = []commercial.AccessPolicy{}
	}
	for i := range out.Data {
		if err := checkedPolicy(&out.Data[i], tenant, kind); err != nil {
			return commercial.PolicyList{}, err
		}
	}
	return out, nil
}

func (e *enterpriseClient) policyItem(ctx context.Context, tenant, actor, id, lang, method, path string, values *commercial.PolicyMutation) (commercial.AccessPolicy, error) {
	var out commercial.AccessPolicy
	if path != "" && id == "" {
		return out, errScope
	}
	q := roleParams(commercial.RoleQuery{Language: lang})
	if id != "" {
		q.Set("id", id)
	}
	var body any
	var kind string
	if values != nil {
		body, kind = *values, values.Kind
	}
	if err := e.accessPolicyCall(ctx, tenant, actor, method, path, q, body, &out); err != nil {
		return commercial.AccessPolicy{}, err
	}
	if path == "/item" && out.ID != id || checkedPolicy(&out, tenant, kind) != nil {
		return commercial.AccessPolicy{}, errResponse
	}
	return out, nil
}

func (e *enterpriseClient) AccessPolicy(ctx context.Context, tenant, actor, id, lang string) (commercial.AccessPolicy, error) {
	return e.policyItem(ctx, tenant, actor, id, lang, "GET", "/item", nil)
}

func (e *enterpriseClient) CopyPolicy(ctx context.Context, tenant, actor, id, lang string) (commercial.AccessPolicy, error) {
	return e.policyItem(ctx, tenant, actor, id, lang, "POST", "/copy", nil)
}

func (e *enterpriseClient) SavePolicy(ctx context.Context, tenant, actor, id, lang string, v commercial.PolicyMutation) (commercial.AccessPolicy, error) {
	if v.Permissions == nil {
		v.Permissions = []string{}
	}
	if id != "" {
		v.Kind = ""
		return e.policyItem(ctx, tenant, actor, id, lang, "PUT", "/item", &v)
	}
	if !resourceKind(v.Kind) {
		return commercial.AccessPolicy{}, errScope
	}
	return e.policyItem(ctx, tenant, actor, "", lang, "POST", "", &v)
}

func (e *enterpriseClient) DeletePolicy(ctx context.Context, tenant, actor, id, lang string) error {
	if id == "" {
		return errScope
	}
	q := roleParams(commercial.RoleQuery{Language: lang})
	q.Set("id", id)
	return e.accessPolicyCall(ctx, tenant, actor, "DELETE", "/item", q, nil, &struct{}{})
}
