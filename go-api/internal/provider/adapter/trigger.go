package adapter

import (
	"context"
	"net/url"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

func (r declarationRow) trigger(tenant string) (domain.TriggerProvider, error) {
	p, err := r.provider(tenant)
	if err != nil || r.Tenant != tenant {
		return domain.TriggerProvider{}, domain.ErrProtocol
	}
	meta := p.Declaration["identity"].(domain.Object)
	meta["name"] = p.ID.String()
	list, ok := p.Declaration["events"].([]any)
	if !ok {
		return domain.TriggerProvider{}, domain.ErrProtocol
	}
	seen := map[string]bool{}
	for _, raw := range list {
		item, _ := raw.(domain.Object)
		identity, _ := item["identity"].(domain.Object)
		name, _ := identity["name"].(string)
		if name == "" || seen[name] {
			return domain.TriggerProvider{}, domain.ErrProtocol
		}
		seen[name] = true
		identity["provider"] = p.ID.String()
	}
	return domain.TriggerProvider(p), nil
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
