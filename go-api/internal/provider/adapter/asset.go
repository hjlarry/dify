package adapter

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net/url"
	"strings"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

// Asset distinguishes immutable public asset IDs from paths inside a specific
// plugin package. Only the latter are sent as a file_path query argument.
func (c *Client) Asset(ctx context.Context, tenant, identifier, name string) ([]byte, error) {
	if len(name) > 1024 || !fs.ValidPath(name) || name == "." || strings.ContainsAny(name, "\\%?#\x00\r\n") {
		return nil, domain.ErrInvalid
	}
	req := request{tenant: tenant, method: "GET"}
	if identifier == "" {
		if strings.Contains(name, "/") {
			return nil, domain.ErrInvalid
		}
		req.path = "asset/" + name
	} else {
		if !domain.ValidIdentifier(identifier) {
			return nil, domain.ErrInvalid
		}
		req.path = "extract-asset/"
		req.query = url.Values{"plugin_unique_identifier": {identifier}, "file_path": {name}}
	}
	res, err := c.send(ctx, req)
	if err != nil {
		var e *domain.PluginError
		if errors.As(err, &e) && e.Status == 404 {
			return nil, domain.ErrMissing
		}
		return nil, err
	}
	defer func() { _ = res.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxBody+1))
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, domain.ErrDaemon
	}
	if len(raw) > maxBody {
		return nil, domain.ErrProtocol
	}
	return raw, nil
}
