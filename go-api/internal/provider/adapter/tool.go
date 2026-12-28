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
	var row struct {
		Tenant      string        `json:"tenant_id"`
		Provider    string        `json:"provider"`
		Plugin      string        `json:"plugin_id"`
		Identifier  string        `json:"plugin_unique_identifier"`
		Declaration domain.Object `json:"declaration"`
	}
	err := c.unary(ctx, request{method: "GET", tenant: tenant, path: "management/tool", query: url.Values{"provider": {id.Name}, "plugin_id": {id.Plugin}}}, &row)
	if err != nil {
		return out, err
	}
	actual, err := domain.ProviderID(row.Plugin, row.Provider)
	identity, _ := row.Declaration["identity"].(domain.Object)
	if err != nil || actual != id || row.Tenant != "" && row.Tenant != tenant || row.Identifier == "" || id.Check(row.Identifier) != nil || identity["name"] != id.Name && identity["name"] != id.String() {
		return out, domain.ErrProtocol
	}
	identity["name"] = id.String()
	tools, _ := row.Declaration["tools"].([]any)
	for _, v := range tools {
		tool, _ := v.(domain.Object)
		meta, ok := tool["identity"].(domain.Object)
		if !ok {
			return out, domain.ErrProtocol
		}
		meta["provider"] = id.String()
	}
	return domain.ToolProvider{ID: id, Identifier: row.Identifier, Declaration: row.Declaration}, nil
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

func (c *Client) RefreshTool(ctx context.Context, d domain.Dispatch, redirect string, client domain.Credentials) (domain.Credentials, int64, error) {
	var out struct {
		Credentials domain.Credentials `json:"credentials"`
		ExpiresAt   *int64             `json:"expires_at"`
	}
	if err := c.first(ctx, d, "oauth/refresh_credentials", domain.Object{"redirect_uri": redirect, "system_credentials": client}, &out); err != nil {
		return nil, 0, err
	}
	if out.ExpiresAt == nil || out.Credentials == nil {
		return nil, 0, domain.ErrProtocol
	}
	return out.Credentials, *out.ExpiresAt, nil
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
