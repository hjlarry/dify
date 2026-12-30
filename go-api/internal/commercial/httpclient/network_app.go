package httpclient

import (
	"context"
	"encoding/json"
	"net/url"
	"time"

	"github.com/langgenius/dify/go-api/internal/commercial"
)

func bindingPath(tenant, app string) string {
	return "/tenants/" + url.PathEscape(tenant) + "/apps/" + url.PathEscape(app) + "/network-access-group"
}

type networkBinding struct {
	ID        string      `json:"id"`
	Tenant    string      `json:"tenantId"`
	App       string      `json:"appId"`
	Group     *string     `json:"groupId"`
	Enabled   *bool       `json:"enabled"`
	Points    []string    `json:"accessPoints"`
	Version   json.Number `json:"version"`
	UpdatedBy *string     `json:"updatedByAccountId"`
	CreatedAt time.Time   `json:"createdAt"`
	UpdatedAt time.Time   `json:"updatedAt"`
}

func (c *billingClient) appPolicy(ctx context.Context, t commercial.NetworkTarget, method string, q url.Values, body any) (commercial.NetworkAppPolicy, error) {
	var out struct {
		Tenant    string          `json:"tenantId"`
		App       string          `json:"appId"`
		Entitled  *bool           `json:"entitled"`
		Effective *bool           `json:"effectiveEnabled"`
		Binding   *networkBinding `json:"binding"`
	}
	var empty commercial.NetworkAppPolicy
	if err := c.network.request(ctx, method, bindingPath(t.Tenant, t.App), q, nil, body, &out); err != nil {
		return empty, networkError(err)
	}
	if out.Effective == nil {
		return empty, commercial.ErrNetworkResponse
	}
	result := commercial.NetworkAppPolicy{Effective: *out.Effective}
	if method == "GET" {
		if out.Tenant != t.Tenant || out.App != t.App || out.Entitled == nil {
			return empty, commercial.ErrNetworkResponse
		}
		result.Entitled = *out.Entitled
		if out.Binding == nil {
			return result, nil
		}
	}
	v := out.Binding
	if v == nil || v.ID == "" || v.Tenant != t.Tenant || v.App != t.App || v.Enabled == nil || v.Points == nil || v.UpdatedBy == nil || v.CreatedAt.IsZero() || v.UpdatedAt.IsZero() {
		return empty, commercial.ErrNetworkResponse
	}
	version, err := v.Version.Int64()
	if err != nil || version < 1 {
		return empty, commercial.ErrNetworkResponse
	}
	if v.Group != nil && *v.Group == "" {
		v.Group = nil
	}
	if *v.Enabled && v.Group == nil {
		return empty, commercial.ErrNetworkResponse
	}
	result.Binding = &commercial.NetworkBinding{ID: v.ID, Tenant: t.Tenant, App: t.App, Enabled: *v.Enabled, Group: v.Group, Points: v.Points, Version: version, UpdatedBy: v.UpdatedBy, CreatedAt: v.CreatedAt, UpdatedAt: v.UpdatedAt}
	return result, nil
}

func (c *billingClient) NetworkBinding(ctx context.Context, t commercial.NetworkTarget) (commercial.NetworkAppPolicy, error) {
	return c.appPolicy(ctx, t, "GET", actorQuery(t), nil)
}
func (c *billingClient) UpdateNetworkBinding(ctx context.Context, t commercial.NetworkTarget, v commercial.NetworkBindingEdit) (commercial.NetworkAppPolicy, error) {
	body := map[string]any{"tenantId": t.Tenant, "appId": t.App, "actorAccountId": t.Actor, "groupId": v.Group, "accessPoints": v.Points, "expectedVersion": v.Version, "enabled": v.Enabled}
	return c.appPolicy(ctx, t, "PUT", nil, body)
}
func (c *billingClient) NetworkStatus(ctx context.Context, t commercial.NetworkTarget) (commercial.NetworkAppStatus, error) {
	var out struct {
		Entitled   *bool    `json:"entitled"`
		Configured *bool    `json:"configured"`
		Enabled    *bool    `json:"enabled"`
		Points     []string `json:"accessPoints"`
	}
	if err := c.network.request(ctx, "GET", bindingPath(t.Tenant, t.App)+"/status", actorQuery(t), nil, nil, &out); err != nil {
		return commercial.NetworkAppStatus{}, networkError(err)
	}
	if out.Entitled == nil || out.Configured == nil || out.Enabled == nil || out.Points == nil {
		return commercial.NetworkAppStatus{}, commercial.ErrNetworkResponse
	}
	return commercial.NetworkAppStatus{Entitled: *out.Entitled, Configured: *out.Configured, Enabled: *out.Enabled, Points: out.Points}, nil
}
func (c *billingClient) CleanupNetworkBinding(ctx context.Context, tenant, app string) (bool, error) {
	return c.deleteNetwork(ctx, bindingPath(tenant, app)+"-binding", nil)
}
