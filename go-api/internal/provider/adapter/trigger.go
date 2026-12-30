package adapter

import (
	"context"
	"net/url"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

func (r declarationRow) trigger(tenant string) (domain.TriggerProvider, error) {
	p, err := r.catalog(tenant, "events")
	return domain.TriggerProvider(p), err
}

func (c *Client) TriggerProvider(ctx context.Context, tenant string, id domain.ID) (domain.TriggerProvider, error) {
	var row declarationRow
	if err := id.Check(""); err != nil {
		return domain.TriggerProvider{}, err
	}
	query := url.Values{"provider": {id.Name}, "plugin_id": {id.Plugin}}
	if err := c.unary(ctx, request{method: "GET", tenant: tenant, path: "management/trigger", query: query}, &row); err != nil {
		return domain.TriggerProvider{}, err
	}
	p, err := row.trigger(tenant)
	if err != nil || p.ID != id {
		return domain.TriggerProvider{}, domain.ErrProtocol
	}
	return p, nil
}

func (c *Client) TriggerProviders(ctx context.Context, tenant string) ([]domain.TriggerProvider, error) {
	var rows []declarationRow
	if err := c.unary(ctx, request{method: "GET", tenant: tenant, path: "management/triggers", query: url.Values{"page": {"1"}, "page_size": {"256"}}}, &rows); err != nil {
		return nil, err
	}
	out := make([]domain.TriggerProvider, 0, len(rows))
	seen := map[domain.ID]bool{}
	for _, r := range rows {
		p, err := r.trigger(tenant)
		if err != nil || seen[p.ID] {
			return nil, domain.ErrProtocol
		}
		seen[p.ID] = true
		out = append(out, p)
	}
	return out, nil
}

func (c *Client) Subscribe(ctx context.Context, d domain.Dispatch, endpoint string, params domain.Object) (domain.TriggerRegistration, error) {
	return c.triggerRegistration(ctx, d, "trigger/subscribe", domain.Object{"endpoint": endpoint, "parameters": params})
}

func (c *Client) RefreshTrigger(ctx context.Context, d domain.Dispatch, sub domain.TriggerRegistration) (domain.TriggerRegistration, error) {
	d.User, d.App = "system", ""
	return c.triggerRegistration(ctx, d, "trigger/refresh", domain.Object{"subscription": sub})
}

func (c *Client) triggerRegistration(ctx context.Context, d domain.Dispatch, route string, data domain.Object) (domain.TriggerRegistration, error) {
	var reply struct {
		Subscription struct {
			Endpoint   string             `json:"endpoint"`
			Parameters domain.Object      `json:"parameters"`
			Properties domain.Credentials `json:"properties"`
			Expires    *int32             `json:"expires_at"`
		} `json:"subscription"`
	}
	data["credential_type"] = d.CredentialType
	if err := c.first(ctx, d, route, data, &reply); err != nil {
		return domain.TriggerRegistration{}, err
	}
	registered := reply.Subscription
	if registered.Expires == nil || registered.Endpoint == "" || registered.Properties == nil {
		return domain.TriggerRegistration{}, domain.ErrProtocol
	}
	return domain.TriggerRegistration{Endpoint: registered.Endpoint, Parameters: registered.Parameters, Properties: registered.Properties, Expires: *registered.Expires}, nil
}

func (c *Client) Unsubscribe(ctx context.Context, d domain.Dispatch, sub domain.TriggerRegistration) error {
	var reply struct {
		Subscription struct {
			Success *bool `json:"success"`
		} `json:"subscription"`
	}
	data := domain.Object{"subscription": sub, "credential_type": d.CredentialType}
	if err := c.first(ctx, d, "trigger/unsubscribe", data, &reply); err != nil {
		return err
	}
	if reply.Subscription.Success == nil {
		return domain.ErrProtocol
	}
	if !*reply.Subscription.Success {
		return domain.ErrSubscriptionProvider
	}
	return nil
}
