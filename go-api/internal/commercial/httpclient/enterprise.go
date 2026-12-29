package httpclient

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/commercial"
)

type enterpriseClient struct {
	main, rbac, manager     upstream
	enterprise, rbacEnabled bool
	datasetOperators        bool
}

var errScope = errors.New("invalid enterprise request scope")

func (e *enterpriseClient) SystemInfo(ctx context.Context) (map[string]any, error) {
	var out map[string]any
	if !e.enterprise {
		return map[string]any{}, nil
	}
	err := e.main.request(ctx, "GET", "/info", nil, nil, nil, &out)
	return out, err
}
func (e *enterpriseClient) WorkspaceInfo(ctx context.Context, tenant string) (map[string]any, error) {
	if !e.enterprise {
		return map[string]any{}, nil
	}
	if tenant == "" || strings.ContainsAny(tenant, "./") {
		return nil, errScope
	}
	var out map[string]any
	err := e.main.request(ctx, "GET", "/workspace/"+url.PathEscape(tenant)+"/info", nil, nil, nil, &out)
	return out, err
}

func (e *enterpriseClient) WebAppAccessMode(ctx context.Context, app string) (string, error) {
	if !e.enterprise {
		return "public", nil
	}
	if app == "" {
		return "", errScope
	}
	var out struct {
		Mode string `json:"accessMode"`
	}
	if err := e.main.request(ctx, "GET", "/webapp/access-mode/id", url.Values{"appId": {app}}, nil, nil, &out); err != nil {
		return "", err
	}
	switch out.Mode {
	case "public", "private", "private_all", "sso_verified":
		return out.Mode, nil
	}
	return "", errResponse
}

func (e *enterpriseClient) CheckAppAccess(ctx context.Context, tenant, app, subject, kind string) (bool, error) {
	if !e.enterprise {
		return true, nil
	}
	if tenant == "" || app == "" || subject == "" || kind != "account" {
		return false, errScope
	}
	var out struct {
		Allowed *bool `json:"result"`
	}
	err := e.main.request(ctx, "GET", "/webapp/permission", url.Values{"userId": {subject}, "appId": {app}}, nil, nil, &out)
	if err != nil {
		return false, err
	}
	if out.Allowed == nil {
		return false, errResponse
	}
	return *out.Allowed, nil
}

func inner(tenant, account string) http.Header {
	h := http.Header{}
	h.Set("X-Inner-Tenant-Id", tenant)
	h.Set("X-Inner-Account-Id", account)
	return h
}

func (e *enterpriseClient) Permissions(ctx context.Context, tenant, account string, resources commercial.Resources) (commercial.Permissions, error) {
	var perms commercial.Permissions
	if !e.rbacEnabled {
		return perms, nil
	}
	if tenant == "" || account == "" {
		return perms, errScope
	}
	params := url.Values{}
	for k, id := range map[string]string{"app_id": resources.App, "dataset_id": resources.Dataset, "agent_id": resources.Agent} {
		if id != "" {
			params.Set(k, id)
		}
	}
	err := e.rbac.request(ctx, "GET", "/rbac/my-permissions", params, inner(tenant, account), nil, &perms)
	if err != nil {
		return commercial.Permissions{}, err
	}
	if perms.Workspace.Keys == nil {
		return commercial.Permissions{}, errResponse
	}
	for _, resource := range []*commercial.ResourcePermissions{&perms.App, &perms.Dataset, &perms.Agent} {
		if resource.Default == nil {
			resource.Default = []string{}
		}
		if resource.Overrides == nil {
			resource.Overrides = []commercial.Override{}
		}
	}
	return perms, nil
}

func (e *enterpriseClient) CheckPermission(ctx context.Context, tenant, account, key, id string) (bool, error) {
	if !e.rbacEnabled {
		return true, nil
	}
	kind, _, _ := strings.Cut(key, ".")
	var target commercial.Resources
	if id != "" {
		switch kind {
		case "app":
			target.App = id
		case "dataset":
			target.Dataset = id
		case "agent":
			target.Agent = id
		default:
			return false, errScope
		}
	}
	p, err := e.Permissions(ctx, tenant, account, target)
	if err != nil {
		return false, err
	}
	keys := p.Workspace.Keys
	if id != "" {
		keys = map[string]commercial.ResourcePermissions{"app": p.App, "dataset": p.Dataset, "agent": p.Agent}[kind].For(id)
	}
	return slices.Contains(keys, key), nil
}

func resourceKind(kind string) bool { return kind == "app" || kind == "dataset" || kind == "agent" }

func (e *enterpriseClient) CheckAccess(ctx context.Context, tenant, account, scene, kind, id string) (bool, error) {
	if !e.rbacEnabled {
		return true, nil
	}
	if tenant == "" || account == "" || scene == "" || kind != "" && !resourceKind(kind) || id != "" && kind == "" {
		return false, errScope
	}
	body := map[string]string{"tenant_id": tenant, "account_id": account, "scene": scene}
	if kind != "" {
		body["resource_type"] = kind
	}
	if id != "" {
		body["resource_id"] = id
	}
	var out struct {
		Allowed *bool `json:"allowed"`
	}
	err := e.rbac.request(ctx, "POST", "/rbac/check-access", nil, inner(tenant, account), body, &out)
	if err != nil {
		return false, err
	}
	if out.Allowed == nil {
		return false, errResponse
	}
	return *out.Allowed, nil
}

// SyncCreator must append only the policies for the authenticated creator.
// Replacing a whitelist here would revoke other members' access.
func (e *enterpriseClient) SyncCreator(ctx context.Context, tenant, account, kind, id string) error {
	if !e.rbacEnabled {
		return nil
	}
	if tenant == "" || account == "" || id == "" || !resourceKind(kind) {
		return errScope
	}
	headers := inner(tenant, account)
	key := kind + "_id"
	params := url.Values{"resource_type": {kind}, key: {id}}
	var out struct {
		Data []struct {
			Tenant  string `json:"tenant_id"`
			Account string `json:"account_id"`
			Kind    string `json:"resource_type"`
			ID      string `json:"resource_id"`
			Policy  string `json:"access_policy_id"`
		} `json:"data"`
	}
	err := e.rbac.request(ctx, "PUT", "/rbac/access-policies/creator-member-bindings", params, headers, nil, &out)
	if err != nil {
		return err
	}
	policies := map[string]bool{}
	for _, b := range out.Data {
		if b.Tenant == tenant && b.Account == account && b.Kind == kind && b.ID == id && b.Policy != "" {
			policies[b.Policy] = true
		}
	}
	if len(policies) == 0 {
		return errors.New("missing creator policy binding")
	}
	entries := make([]map[string]any, 0, len(policies))
	for _, policy := range slices.Sorted(maps.Keys(policies)) {
		entries = append(entries, map[string]any{key: id, "account_ids": []string{account}, "policy_id": policy})
	}
	var result map[string]any
	return e.rbac.request(ctx, "POST", "/rbac/"+kind+"s/whitelist/members/batch", nil, headers, map[string]any{"data": entries}, &result)
}

func (e *enterpriseClient) AppWhitelist(ctx context.Context, tenant, account string) (commercial.Whitelist, error) {
	return e.whitelist(ctx, tenant, account, "apps")
}

func (e *enterpriseClient) DatasetWhitelist(ctx context.Context, tenant, account string) (commercial.Whitelist, error) {
	return e.whitelist(ctx, tenant, account, "datasets")
}

func (e *enterpriseClient) whitelist(ctx context.Context, tenant, account, resources string) (commercial.Whitelist, error) {
	if !e.rbacEnabled {
		return commercial.Whitelist{Unrestricted: true}, nil
	}
	if tenant == "" || account == "" {
		return commercial.Whitelist{}, errScope
	}
	var out commercial.Whitelist
	err := e.rbac.request(ctx, "GET", "/rbac/"+resources+"/whitelist/resources", nil, inner(tenant, account), nil, &out)
	return out, err
}

func (e *enterpriseClient) AppDeletable(ctx context.Context, app string) (bool, error) {
	if !e.enterprise || app == "" {
		return false, errScope
	}
	var out struct {
		Deletable *bool `json:"deletable"`
	}
	if err := e.main.request(ctx, "POST", "/app-deploy/lifecycle/app-deletable", nil, nil, map[string]string{"appId": app}, &out); err != nil {
		return false, err
	}
	if out.Deletable == nil {
		return false, errResponse
	}
	return *out.Deletable, nil
}

// VerifyMCPIdentity is only called by a tools/call on the Enterprise edition.
// Never forward a verifier's diagnostics (which may echo tokens) over RPC.
func (e *enterpriseClient) VerifyMCPIdentity(ctx context.Context, token, app string) (string, error) {
	if !e.enterprise || token == "" || app == "" {
		return "", commercial.ErrMCPIdentity
	}
	var out struct {
		Email string `json:"email"`
	}
	if err := e.main.request(ctx, "POST", "/mcp/verify-token", nil, nil, map[string]string{"token": token, "app_id": app}, &out); err != nil || strings.TrimSpace(out.Email) == "" {
		return "", commercial.ErrMCPIdentity
	}
	return out.Email, nil
}

func (e *enterpriseClient) MemberRoles(ctx context.Context, tenant, actor string, ids []string, language string) (map[string][]commercial.MemberRole, error) {
	if tenant == "" || actor == "" || !e.rbacEnabled {
		return nil, errScope
	}
	data := map[string][]commercial.MemberRole{}
	if len(ids) == 0 {
		return data, nil
	}
	query := url.Values{}
	if language != "" {
		query.Set("language", language)
	}
	err := e.rbac.request(ctx, "POST", "/rbac/members/rbac-roles/batch", query, inner(tenant, actor), map[string][]string{"member_ids": ids}, &data)
	if err != nil {
		return nil, err
	}
	if data == nil {
		return nil, errResponse
	}
	for _, roles := range data {
		for _, role := range roles {
			if role.ID == "" || role.Name == "" {
				return nil, errResponse
			}
		}
	}
	return data, nil
}

func (e *enterpriseClient) AppSSOChangedAt(ctx context.Context) (time.Time, error) {
	var at time.Time
	if !e.enterprise {
		return at, commercial.ErrExternalLogin
	}
	err := e.main.request(ctx, "GET", "/sso/app/last-update-time", nil, nil, nil, &at)
	return at, err
}

func (e *enterpriseClient) ExternalApps(ctx context.Context, page, limit int, mode, name string) ([]commercial.ExternalApp, int, error) {
	if !e.enterprise {
		return nil, 0, commercial.ErrExternalLogin
	}
	if page < 1 || limit < 1 || limit > 100 {
		return nil, 0, errScope
	}
	body := map[string]any{"page": page, "limit": limit}
	if mode != "" {
		body["mode"] = mode
	}
	if name != "" {
		body["name"] = name
	}
	var result struct {
		Data  []commercial.ExternalApp `json:"data"`
		Total int                      `json:"total"`
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := e.main.request(ctx, "POST", "/webapp/externally-accessible-apps", nil, nil, body, &result); err != nil {
		return nil, 0, err
	}
	if len(result.Data) > limit || result.Total < len(result.Data) {
		return nil, 0, errResponse
	}
	for _, item := range result.Data {
		if uuid.Validate(item.ID) != nil || uuid.Validate(item.Tenant) != nil {
			return nil, 0, errResponse
		}
	}
	return result.Data, result.Total, nil
}

func (e *enterpriseClient) CheckCredentialPolicy(ctx context.Context, id, provider string, kind commercial.CredentialType) error {
	if !e.enterprise || id == "" {
		return nil
	}
	if e.manager.client == nil {
		return commercial.ErrCredentialCheck
	}
	if provider == "" || kind != commercial.ModelCredential && kind != commercial.ToolCredential {
		return errScope
	}
	body := map[string]any{"dify_credential_id": id, "provider": provider, "credential_type": kind}
	var out struct {
		Result *bool `json:"result"`
	}
	err := e.manager.request(ctx, "POST", "/check-credential-policy-compliance", nil, nil, body, &out)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil || out.Result == nil {
		return commercial.ErrCredentialCheck
	}
	if !*out.Result {
		return commercial.ErrCredentialDenied
	}
	return nil
}

func (e *enterpriseClient) RetainPluginVersion(ctx context.Context, tenant, identifier string) error {
	if !e.enterprise {
		return nil
	}
	if e.manager.client == nil || tenant == "" || identifier == "" {
		return errScope
	}
	body := map[string]string{"tenant_id": tenant, "plugin_unique_identifier": identifier}
	return e.manager.request(ctx, "POST", "/pre-uninstall-plugin", nil, nil, body, &struct{}{})
}

func (e *enterpriseClient) IssueMCPIdentity(ctx context.Context, principal commercial.MCPPrincipal) (string, error) {
	if !e.enterprise || principal.Tenant == "" || principal.User == "" || principal.Audience == "" || principal.Role != "account" && principal.Role != "end_user" {
		return "", commercial.ErrMCPIdentity
	}
	var out struct {
		Token   string   `json:"token"`
		Expires *float64 `json:"expires_at"`
	}
	if err := e.main.request(ctx, "POST", "/mcp/issue-token", nil, nil, principal, &out); err != nil || strings.TrimSpace(out.Token) == "" || out.Expires == nil {
		return "", commercial.ErrMCPIdentity
	}
	return out.Token, nil
}

func (e *enterpriseClient) WorkspacePolicy(ctx context.Context, tenant string) (commercial.WorkspacePolicy, error) {
	if !e.enterprise {
		return commercial.CommunityPorts{}.WorkspacePolicy(ctx, tenant)
	}
	if tenant == "" || strings.ContainsAny(tenant, "./") {
		return commercial.WorkspacePolicy{}, errScope
	}
	var out struct {
		Permission commercial.WorkspacePolicy `json:"permission"`
	}
	if err := e.main.request(ctx, "GET", "/workspaces/"+url.PathEscape(tenant)+"/permission", nil, nil, nil, &out); err != nil {
		return commercial.WorkspacePolicy{}, err
	}
	if out.Permission.Tenant != tenant {
		return commercial.WorkspacePolicy{}, errResponse
	}
	return out.Permission, nil
}
