package usecase

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

// Recognized token types share one per-token rate window, even when the
// credential is invalid. Unknown prefixes do not allocate Redis keys.
func (c *Console) OpenBearer(ctx context.Context, token string) (domain.OpenCaller, error) {
	var empty domain.OpenCaller
	if c.Config.Edition == "ENTERPRISE" {
		if err := c.CheckLicense(ctx); err != nil {
			var e *domain.Rejection
			if errors.As(err, &e) && e.Code == "unauthorized_and_force_logout" {
				return empty, domain.Reject(403, "forbidden", "license_invalid")
			}
			return empty, err
		}
	}
	if c.Config.DisableBearer {
		return empty, domain.Reject(503, "unknown", "Internal Server Error")
	}
	if token == "" {
		return empty, domain.Reject(401, "unauthorized", "bearer required")
	}
	pat, key := strings.HasPrefix(token, "dpat_"), strings.HasPrefix(token, "sk-")
	if !pat && !key && !strings.HasPrefix(token, "dfoa_") && !strings.HasPrefix(token, "dfok_") && !strings.HasPrefix(token, "dfoe_") {
		return empty, domain.ErrBearerInvalid
	}
	digest := domain.OAuthDigest(token)
	if err := c.limitBearer(ctx, digest); err != nil {
		return empty, err
	}
	switch {
	case pat:
		g, err := c.PersonalGrant(ctx, token)
		if errors.Is(err, domain.ErrPersonalInvalid) {
			return empty, domain.ErrBearerInvalid
		}
		if err != nil {
			return empty, err
		}
		return domain.OpenCaller{Account: g.Account, Token: g.Token, Personal: &g}, nil
	case key:
		k, err := c.Accounts.OpenKey(ctx, token)
		if err != nil {
			return empty, err
		}
		return domain.OpenCaller{Token: k.Token, Key: &k}, nil
	default:
		b, err := c.Accounts.OAuthBearer(ctx, domain.OAuthCredential{Digest: digest, External: strings.HasPrefix(token, "dfoe_"), Resource: domain.OpenAPIResource, AllowGrants: !c.Config.DisableOpenMCP})
		if err != nil {
			return empty, err
		}
		return domain.OpenCaller{Token: b.Token, Account: b.Account, OAuth: &b}, nil
	}
}

func (c *Console) OpenAccount(ctx context.Context, caller domain.OpenCaller) (domain.AccountProfile, []domain.Workspace, *string, error) {
	var zero domain.AccountProfile
	wait, err := c.Sessions.Reserve(ctx, "account:account:"+caller.Account, 60, time.Minute)
	if err != nil {
		return zero, nil, nil, err
	}
	if wait > 0 {
		return zero, nil, nil, domain.Reject(429, "too_many_requests", "rate_limited")
	}
	profile, err := c.Accounts.Profile(ctx, caller.Account)
	if err != nil {
		return zero, nil, nil, err
	}
	ws, err := c.Accounts.OpenMemberships(ctx, caller.Account)
	if err != nil {
		return zero, nil, nil, err
	}
	// Select the default *before* filtering. A scoped token that hides the
	// account's default never substitutes an unrelated workspace.
	var id *string
	for _, w := range ws {
		if id == nil || w.Current {
			id = &w.ID
		}
		if w.Current {
			break
		}
	}
	if g := caller.Personal; g != nil {
		visible := ws[:0]
		for _, w := range ws {
			if g.AllowsWorkspace(w.ID) {
				visible = append(visible, w)
			}
		}
		ws = visible
		if id != nil && !g.AllowsWorkspace(*id) {
			id = nil
		}
	}
	return profile, ws, id, nil
}

func (c *Console) OpenWorkspaces(ctx context.Context, caller domain.OpenCaller) ([]domain.Workspace, error) {
	if caller.Resource != nil {
		return []domain.Workspace{caller.Resource.Workspace}, nil
	}
	ws, err := c.Accounts.OpenMemberships(ctx, caller.Account)
	if err != nil {
		return nil, err
	}
	if g := caller.Personal; g != nil {
		visible := ws[:0]
		for _, w := range ws {
			if g.DiscoversWorkspace(w.ID) {
				visible = append(visible, w)
			}
		}
		ws = visible
	}
	if g := caller.OAuth; g != nil && g.Tenant != "" {
		for _, w := range ws {
			if w.ID == g.Tenant {
				return []domain.Workspace{w}, nil
			}
		}
		return []domain.Workspace{}, nil
	}
	return ws, nil
}

func (c *Console) openWorkspace(ctx context.Context, caller domain.OpenCaller, tenant string, discovery bool) (domain.Workspace, error) {
	var empty domain.Workspace
	w, err := c.Accounts.OpenWorkspace(ctx, caller.Account, tenant)
	if err != nil {
		return empty, err
	}
	if discovery && w.Status == "archive" {
		return empty, domain.ErrOpenWorkspace
	}
	if g := caller.Personal; g != nil && !discovery {
		if w.Status == "archive" {
			return empty, domain.ErrOpenWorkspace
		}
		if !g.AllowsWorkspace(w.ID) {
			return empty, domain.Reject(403, "forbidden", "Workspace is outside the PAT scope.")
		}
		if w.Role == "" || w.Status != "normal" {
			return empty, domain.Reject(403, "forbidden", "Current workspace membership is unavailable.")
		}
	}
	if g := caller.OAuth; g != nil && g.Tenant != "" {
		if w.Status == "archive" {
			return empty, domain.ErrOpenWorkspace
		}
		if w.ID != g.Tenant {
			return empty, domain.Reject(403, "forbidden", "workspace_not_granted")
		}
	}
	if w.Role == "" {
		return empty, domain.ErrOpenWorkspace
	}
	return w, nil
}

// Grant-backed sign-ins can act on the chosen workspace, but cannot
// manage the underlying account or revoke other sessions.
func (c *Console) AuthorizeOpen(ctx context.Context, caller *domain.OpenCaller, policy domain.OpenPolicy, tenant, app string, write bool) error {
	if err := c.authorizeBearer(ctx, caller, policy, tenant, app, write); err != nil {
		return err
	}
	if policy.App != 0 {
		if err := c.authorizeOpenApp(ctx, caller, policy.App, app); err != nil {
			return err
		}
		if (policy.App == domain.RunApp || policy.App == domain.JobApp) && caller.Account == "" {
			return c.mountOpenEndUser(ctx, caller)
		}
	}
	return nil
}

func (c *Console) authorizeBearer(ctx context.Context, caller *domain.OpenCaller, policy domain.OpenPolicy, tenant, app string, write bool) error {
	if caller.Personal != nil && !policy.Personal {
		return domain.Reject(403, "forbidden", "personal_access_token_not_supported")
	}
	if caller.Key != nil {
		if !policy.Resource {
			return domain.Reject(403, "forbidden", "unsupported_token_type")
		}
		grant, err := c.Accounts.AuthorizeKey(ctx, *caller.Key, tenant, app)
		if err != nil {
			return err
		}
		caller.Resource = &grant
		return nil
	}
	if caller.External() {
		if !policy.External {
			return domain.Reject(403, "forbidden", "unsupported_token_type")
		}
		if c.Config.Edition != "ENTERPRISE" {
			return domain.Reject(403, "forbidden", "external_sso_requires_ee")
		}
		changed, err := c.Enterprise.AppSSOChangedAt(ctx)
		if err != nil {
			return domain.Reject(503, "unknown", "Internal Server Error")
		}
		if caller.OAuth.CreatedAt.Before(changed) {
			return domain.Reject(401, "unauthorized", "SSO settings have been updated. Please sign in again.")
		}
		if policy.AppDiscovery && tenant != "" {
			return domain.ErrOpenWorkspace
		}
		return nil
	}
	if policy.Workspace || policy.AppDiscovery && tenant != "" {
		w, err := c.openWorkspace(ctx, *caller, tenant, policy.AppDiscovery)
		if err != nil {
			return err
		}
		if write && w.Status != "normal" {
			return domain.ErrOpenWorkspace
		}
		caller.Workspace = &w
	}
	if b := caller.OAuth; b != nil {
		if b.Grant != "" && !policy.Grant {
			return domain.Reject(403, "forbidden", "insufficient_scope")
		}
		if !b.Allows(write || policy.WriteGrant) {
			return domain.ErrGrantScope
		}
		if b.Status == "" {
			return domain.Reject(401, "unauthorized", "account not found")
		}
		if b.Status != "active" {
			return domain.Reject(401, "unauthorized", "account is not active")
		}
	}
	return nil
}

func (c *Console) limitBearer(ctx context.Context, digest string) error {
	if limit := c.Config.OpenAPIPerMinute; limit > 0 {
		delay, err := c.Sessions.Reserve(ctx, "token_id:token:"+digest, limit, time.Minute)
		if err != nil {
			return err
		}
		if delay != 0 {
			return domain.BearerLimit{RetryAfter: delay}
		}
	}
	return nil
}
