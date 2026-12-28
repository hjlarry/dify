package adapter

import (
	"context"
	"encoding/json"
	"net/url"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

// OnlineDocuments relays page batches as the plugin emits them. The same
// workspace may span several messages.
func (c *Client) OnlineDocuments(ctx context.Context, d domain.Dispatch, emit func(domain.Object) error) error {
	data := domain.Object{"datasource": d.ID.Name, "datasource_parameters": domain.Object{}}
	return c.stream(ctx, d, "datasource/get_online_document_pages", data, func(raw json.RawMessage) error {
		var chunk struct {
			Result []domain.Object `json:"result"`
		}
		if json.Unmarshal(raw, &chunk) != nil || chunk.Result == nil {
			return domain.ErrProtocol
		}
		for _, workspace := range chunk.Result {
			if _, ok := workspace["pages"].([]any); !ok {
				return domain.ErrProtocol
			}
			if err := emit(workspace); err != nil {
				return err
			}
		}
		return nil
	})
}

type datasourceRow struct {
	Tenant      string        `json:"tenant_id"`
	Plugin      string        `json:"plugin_id"`
	Provider    string        `json:"provider"`
	Identifier  string        `json:"plugin_unique_identifier"`
	Declaration domain.Object `json:"declaration"`
}

func (r datasourceRow) source(tenant string) (domain.Datasource, error) {
	id, err := domain.ProviderID(r.Plugin, r.Provider)
	meta, _ := r.Declaration["identity"].(domain.Object)
	if err != nil || r.Tenant != "" && r.Tenant != tenant || r.Identifier == "" || id.Check(r.Identifier) != nil || meta["name"] != id.Name && meta["name"] != id.String() {
		return domain.Datasource{}, domain.ErrProtocol
	}
	return domain.Datasource{ID: id, Identifier: r.Identifier, Declaration: r.Declaration}, nil
}
func (c *Client) Datasources(ctx context.Context, tenant string) ([]domain.Datasource, error) {
	var rows []datasourceRow
	if err := c.unary(ctx, request{method: "GET", tenant: tenant, path: "management/datasources", query: url.Values{"page": {"1"}, "page_size": {"256"}}}, &rows); err != nil {
		return nil, err
	}
	out := make([]domain.Datasource, 0, len(rows))
	seen := map[domain.ID]bool{}
	for _, r := range rows {
		item, err := r.source(tenant)
		if err != nil || seen[item.ID] {
			return nil, domain.ErrProtocol
		}
		out = append(out, item)
		seen[item.ID] = true
	}
	return out, nil
}
func (c *Client) Datasource(ctx context.Context, tenant string, id domain.ID) (domain.Datasource, error) {
	var r datasourceRow
	if err := id.Check(""); err != nil {
		return domain.Datasource{}, err
	}
	if err := c.unary(ctx, request{method: "GET", tenant: tenant, path: "management/datasource", query: url.Values{"provider": {id.Name}, "plugin_id": {id.Plugin}}}, &r); err != nil {
		return domain.Datasource{}, err
	}
	p, err := r.source(tenant)
	if err != nil || p.ID != id {
		return domain.Datasource{}, domain.ErrProtocol
	}
	return p, nil
}
func (c *Client) ValidateDatasource(ctx context.Context, d domain.Dispatch) error {
	var result struct {
		Result *bool `json:"result"`
	}
	if err := c.first(ctx, d, "datasource/validate_credentials", domain.Object{}, &result); err != nil {
		return err
	}
	if result.Result == nil {
		return domain.ErrProtocol
	}
	if !*result.Result {
		return domain.ErrValidation
	}
	return nil
}
