package adapter

import (
	"context"
	"net/url"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

func (c *Client) ToolProvider(ctx context.Context, tenant string, id domain.ID) (domain.ToolProvider, error) {
	var out domain.ToolProvider
	if err := id.Check(""); err != nil {
		return out, err
	}
	var row declarationRow
	err := c.unary(ctx, request{method: "GET", tenant: tenant, path: "management/tool", query: url.Values{"provider": {id.Name}, "plugin_id": {id.Plugin}}}, &row)
	if err != nil {
		return out, err
	}
	out, err = row.provider(tenant)
	if err != nil || out.ID != id {
		return domain.ToolProvider{}, domain.ErrProtocol
	}
	identity, _ := row.Declaration["identity"].(domain.Object)
	identity["name"] = id.String()
	tools, _ := row.Declaration["tools"].([]any)
	for _, v := range tools {
		tool, _ := v.(domain.Object)
		meta, ok := tool["identity"].(domain.Object)
		if !ok {
			return domain.ToolProvider{}, domain.ErrProtocol
		}
		meta["provider"] = id.String()
	}
	return out, nil
}

func (c *Client) ValidateTool(ctx context.Context, d domain.Dispatch) error {
	var reply struct {
		Result *bool `json:"result"`
	}
	if err := c.first(ctx, d, "tool/validate_credentials", domain.Object{}, &reply); err != nil {
		return err
	}
	if reply.Result == nil {
		return domain.ErrProtocol
	}
	if !*reply.Result {
		return domain.ErrValidation
	}
	return nil
}

// ToolParameters asks the same provider version and credential resolved for
// invocation. Dynamic parameters override the static declarations by name.
func (c *Client) ToolParameters(ctx context.Context, r domain.ToolRequest) ([]domain.Object, error) {
	var out struct{ Parameters []domain.Object }
	if err := c.first(ctx, r.Dispatch, "tool/get_runtime_parameters", domain.Object{"tool": r.Tool}, &out); err != nil {
		return nil, err
	}
	if out.Parameters == nil {
		return nil, domain.ErrProtocol
	}
	return out.Parameters, nil
}

// ToolProviders matches the Console's first-page management/tools listing.
// Installation reconciliation uses its own complete inventory.
func (c *Client) ToolProviders(ctx context.Context, tenant string) ([]domain.ToolProvider, error) {
	var rows []declarationRow
	if err := c.unary(ctx, request{method: "GET", tenant: tenant, path: "management/tools", query: url.Values{"page": {"1"}, "page_size": {"256"}}}, &rows); err != nil {
		return nil, err
	}
	out := make([]domain.ToolProvider, 0, len(rows))
	seen := map[domain.ID]bool{}
	for _, r := range rows {
		p, err := r.catalog(tenant, "tools")
		if err != nil || seen[p.ID] {
			return nil, domain.ErrProtocol
		}
		seen[p.ID] = true
		out = append(out, p)
	}
	return out, nil
}
