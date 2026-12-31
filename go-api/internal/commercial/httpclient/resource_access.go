package httpclient

import (
	"context"
	"net/url"
	"sort"

	"github.com/langgenius/dify/go-api/internal/commercial"
)

func checkUserPolicies(t commercial.AccessTarget, policies []commercial.AccessPolicy) error {
	for i := range policies {
		if err := checkedPolicy(&policies[i], t.Tenant, t.Kind); err != nil {
			return err
		}
	}
	return nil
}
func (e *enterpriseClient) PolicyUsers(ctx context.Context, t commercial.AccessTarget, q commercial.RoleQuery) (commercial.PolicyUsers, error) {
	var out commercial.PolicyUsers
	if t.Resource == "" {
		return out, errScope
	}
	if err := e.resourceCall(ctx, t, "GET", "user-access-policies", roleParams(q), nil, &out); err != nil {
		return commercial.PolicyUsers{}, err
	}
	out.Data = normalizeList(out.Data)
	for i := range out.Data {
		user := &out.Data[i]
		roles, err := checkedRoles(t.Tenant, user.Roles)
		if err != nil || user.Account.ID == "" || checkUserPolicies(t, user.Policies) != nil {
			return commercial.PolicyUsers{}, errResponse
		}
		user.Roles = roles
		user.Policies = normalizeList(user.Policies)
	}
	return out, nil
}
func (e *enterpriseClient) SaveUserPolicies(ctx context.Context, t commercial.AccessTarget, account string, v commercial.PolicyUserUpdate) (commercial.UserPolicies, error) {
	var out commercial.UserPolicies
	if t.Resource == "" || account == "" && len(v.Accounts) == 0 {
		return out, errScope
	}
	body := map[string][]string{}
	if t.Kind != "dataset" || v.Policies != nil {
		body["access_policy_ids"] = normalizeList(v.Policies)
	}
	if t.Kind != "dataset" || v.Accounts != nil {
		body["account_ids"] = normalizeList(v.Accounts)
	}
	q := url.Values{}
	if account != "" {
		q.Set("account_id", account)
	}
	if err := e.resourceCall(ctx, t, "PUT", "user-access-policies", q, body, &out); err != nil {
		return commercial.UserPolicies{}, err
	}
	out.Policies = normalizeList(out.Policies)
	if err := checkUserPolicies(t, out.Policies); err != nil {
		return commercial.UserPolicies{}, err
	}
	return out, nil
}

func (e *enterpriseClient) ResourceWhitelist(ctx context.Context, t commercial.AccessTarget, automatic *bool) (commercial.ResourceWhitelist, error) {
	var out commercial.ResourceWhitelist
	if t.Resource == "" {
		return out, errScope
	}
	method := "GET"
	var body any
	if automatic != nil {
		method = "PUT"
		body = map[string]bool{"automatic_include_workspace_members": *automatic}
	}
	response := struct {
		*commercial.ResourceWhitelist
		Scope     string  `json:"scope"`
		RBACScope *string `json:"rbac_whitelist_scope"`
	}{ResourceWhitelist: &out}
	if err := e.resourceCall(ctx, t, method, "whitelist", nil, body, &response); err != nil {
		return commercial.ResourceWhitelist{}, err
	}
	out.LegacyScope = response.Scope
	if response.RBACScope != nil {
		out.LegacyScope = *response.RBACScope
	}
	out.Accounts = normalizeList(out.Accounts)
	return out, nil
}

func (e *enterpriseClient) WhitelistConfigs(ctx context.Context, tenant, actor, kind string, ids []string) (commercial.WhitelistConfigs, error) {
	var out commercial.WhitelistConfigs
	if !e.rbacEnabled || tenant == "" || actor == "" || !resourceKind(kind) {
		return out, errScope
	}
	resources := make([]map[string]string, 0, len(ids))
	requested := map[string]bool{}
	for _, id := range ids {
		if id == "" {
			return out, errScope
		}
		resources = append(resources, map[string]string{"resource_type": kind, "resource_id": id})
		requested[id] = true
	}
	if len(resources) == 0 {
		return out, nil
	}
	if err := e.rbac.request(ctx, "POST", "/rbac/whitelist/configs", nil, inner(tenant, actor), map[string]any{"resources": resources}, &out); err != nil {
		return commercial.WhitelistConfigs{}, err
	}
	for _, item := range out.Data {
		if item.Kind != kind || !requested[item.Resource] {
			return commercial.WhitelistConfigs{}, errResponse
		}
		delete(requested, item.Resource)
	}
	return out, nil
}

func (e *enterpriseClient) AppendWhitelist(ctx context.Context, tenant, actor, kind string, entries []commercial.WhitelistEntry) error {
	if !e.rbacEnabled || tenant == "" || actor == "" || !resourceKind(kind) {
		return errScope
	}
	if len(entries) == 0 {
		return nil
	}
	data := make([]map[string]any, 0, len(entries))
	for _, entry := range entries {
		if entry.Resource == "" || entry.Policy == "" || len(entry.Accounts) == 0 {
			return errScope
		}
		data = append(data, map[string]any{kind + "_id": entry.Resource, "policy_id": entry.Policy, "account_ids": entry.Accounts})
	}
	return e.rbac.request(ctx, "POST", "/rbac/"+kind+"s/whitelist/members/batch", nil, inner(tenant, actor), map[string]any{"data": data}, &struct{}{})
}

// SyncCreator appends only the matching policies returned for the authenticated creator.
func (e *enterpriseClient) SyncCreator(ctx context.Context, tenant, actor, kind, id string) error {
	if !e.rbacEnabled {
		return nil
	}
	t := commercial.AccessTarget{Tenant: tenant, Actor: actor, Kind: kind, Resource: id}
	out, err := e.BindCreator(ctx, t)
	if err != nil {
		return err
	}
	ids := map[string]bool{}
	for _, b := range out.Data {
		if b.Tenant == t.Tenant && b.Kind == t.Kind && b.Resource == t.Resource && b.Account == t.Actor && b.Policy != "" {
			ids[b.Policy] = true
		}
	}
	if len(ids) == 0 {
		return errResponse
	}
	entries := make([]commercial.WhitelistEntry, 0, len(ids))
	for id := range ids {
		entries = append(entries, commercial.WhitelistEntry{Resource: t.Resource, Accounts: []string{t.Actor}, Policy: id})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Policy < entries[j].Policy })
	return e.AppendWhitelist(ctx, t.Tenant, t.Actor, t.Kind, entries)
}

// BindCreator is also used by the legacy agent migration, which manages
// whitelist membership separately from the creator's policy bindings.
func (e *enterpriseClient) BindCreator(ctx context.Context, t commercial.AccessTarget) (commercial.PolicyMembers, error) {
	var out commercial.PolicyMembers
	if t.Resource == "" || !resourceKind(t.Kind) {
		return out, errScope
	}
	q := url.Values{"resource_type": {t.Kind}, t.Kind + "_id": {t.Resource}}
	if err := e.accessPolicyCall(ctx, t.Tenant, t.Actor, "PUT", "/creator-member-bindings", q, nil, &out); err != nil {
		return commercial.PolicyMembers{}, err
	}
	return out, nil
}
