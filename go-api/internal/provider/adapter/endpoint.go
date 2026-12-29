package adapter

import (
	"context"
	"errors"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

func (c *Client) Endpoints(ctx context.Context, tenant, plugin string, page, size int) ([]domain.Endpoint, error) {
	route := "endpoint/list"
	query := paging(page, size)
	if plugin != "" {
		if !domain.ValidPluginID(plugin) {
			return nil, domain.ErrInvalid
		}
		route += "/plugin"
		query.Set("plugin_id", plugin)
	}
	var rows []domain.Endpoint
	if err := c.unary(ctx, request{tenant: tenant, path: route, method: "GET", query: query}, &rows); err != nil {
		return nil, err
	}
	if rows == nil {
		return nil, domain.ErrProtocol
	}
	for _, row := range rows {
		if row.Tenant != tenant || plugin != "" && row.Plugin != plugin {
			return nil, domain.ErrPluginIdentity
		}
	}
	return rows, nil
}

func (c *Client) ChangeEndpoint(ctx context.Context, sc domain.Scope, e domain.EndpointChange) error {
	data := domain.Object{}
	switch e.Action {
	case "setup", "update":
		if e.Name == "" || e.Settings == nil {
			return domain.ErrInvalid
		}
		data["user_id"], data["name"], data["settings"] = sc.Account, e.Name, e.Settings
	case "remove", "enable", "disable":
	default:
		return domain.ErrInvalid
	}
	if e.Action == "setup" {
		if !domain.ValidIdentifier(e.Identifier) {
			return domain.ErrInvalid
		}
		data["plugin_unique_identifier"] = e.Identifier
	} else {
		if e.ID == "" {
			return domain.ErrInvalid
		}
		data["endpoint_id"] = e.ID
	}
	var ok bool
	err := c.unary(ctx, request{tenant: sc.Tenant, path: "endpoint/" + e.Action, method: "POST", data: data}, &ok)
	if err != nil {
		var plugin *domain.PluginError
		if errors.As(err, &plugin) {
			if e.Action == "remove" && plugin.Kind == "RecordNotFound" {
				return nil
			}
			if e.Action == "setup" && plugin.Kind == "PluginPermissionDeniedError" {
				return domain.ErrInvalid
			}
		}
		return err
	}
	if !ok {
		return domain.ErrProtocol
	}
	return nil
}
