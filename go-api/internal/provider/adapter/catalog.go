package adapter

import (
	"context"
	"net/url"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

var _ domain.Catalog = (*Client)(nil)

func (c *Client) Providers(ctx context.Context, tenant string) ([]domain.Provider, error) {
	var rows []struct {
		Tenant      string        `json:"tenant_id"`
		Provider    string        `json:"provider"`
		Plugin      string        `json:"plugin_id"`
		Identifier  string        `json:"plugin_unique_identifier"`
		Source      string        `json:"installation_source"`
		Declaration domain.Object `json:"declaration"`
	}
	err := c.unary(ctx, request{method: "GET", tenant: tenant, path: "management/models", query: url.Values{"page": {"1"}, "page_size": {"256"}}}, &rows)
	if err != nil {
		return nil, err
	}
	list := make([]domain.Provider, 0, len(rows))
	seen := map[domain.ID]bool{}
	for _, row := range rows {
		id, err := domain.ProviderID(row.Plugin, row.Provider)
		if err != nil || row.Tenant != tenant || row.Declaration == nil || id.Check(row.Identifier) != nil || seen[id] {
			return nil, domain.ErrProtocol
		}
		name, _ := row.Declaration["provider"].(string)
		if name != "" && name != id.Name && name != id.String() {
			return nil, domain.ErrProtocol
		}
		seen[id] = true
		list = append(list, domain.Provider{ID: id, Identifier: row.Identifier, Source: row.Source, Declaration: row.Declaration})
	}
	return list, nil
}

func (c *Client) ModelInstallations(ctx context.Context, tenant string) ([]domain.Installation, error) {
	var result []domain.Installation
	err := c.unary(ctx, request{method: "GET", tenant: tenant, path: "management/models/bindings"}, &result)
	if err != nil {
		return nil, err
	}
	for _, row := range result {
		id, err := domain.ProviderID(row.Plugin, row.Provider)
		if err != nil || id.Check(row.Identifier) != nil {
			return nil, domain.ErrProtocol
		}
	}
	return result, nil
}

// Daemon installations for tools, datasources and triggers carry the same
// identity. Check the tenant and binary before looking up any credentials.
type declarationRow struct {
	Meta        domain.Object `json:"meta"`
	Tenant      string        `json:"tenant_id"`
	Plugin      string        `json:"plugin_id"`
	Provider    string        `json:"provider"`
	Identifier  string        `json:"plugin_unique_identifier"`
	Declaration domain.Object `json:"declaration"`
}

func (r declarationRow) provider(tenant string) (domain.ToolProvider, error) {
	id, err := domain.ProviderID(r.Plugin, r.Provider)
	meta, _ := r.Declaration["identity"].(domain.Object)
	if err != nil || r.Tenant != "" && r.Tenant != tenant || r.Identifier == "" || id.Check(r.Identifier) != nil || meta["name"] != id.Name && meta["name"] != id.String() {
		return domain.ToolProvider{}, domain.ErrProtocol
	}
	return domain.ToolProvider{ID: id, Identifier: r.Identifier, Declaration: r.Declaration}, nil
}

func (r declarationRow) catalog(tenant, key string) (domain.ToolProvider, error) {
	p, err := r.provider(tenant)
	if err != nil || r.Tenant != tenant {
		return domain.ToolProvider{}, domain.ErrProtocol
	}
	meta := p.Declaration["identity"].(domain.Object)
	meta["name"] = p.ID.String()
	list, ok := p.Declaration[key].([]any)
	if !ok {
		return domain.ToolProvider{}, domain.ErrProtocol
	}
	seen := map[string]bool{}
	for _, raw := range list {
		item, _ := raw.(domain.Object)
		identity, _ := item["identity"].(domain.Object)
		name, _ := identity["name"].(string)
		if name == "" || seen[name] {
			return domain.ToolProvider{}, domain.ErrProtocol
		}
		seen[name] = true
		identity["provider"] = p.ID.String()
	}
	return p, nil
}
