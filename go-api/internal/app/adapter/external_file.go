package adapter

import (
	"context"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/langgenius/dify/go-api/internal/app/domain"
)

// File locations are independent of the Agent origin. Never attach the
// connection's bearer token, follow a redirect, or persist signed query strings.
func (g *ExternalGateway) FetchFile(ctx context.Context, uri string, limit int) ([]byte, string, string, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", uri, nil)
	if err != nil || req.URL.Fragment != "" || len(uri) > 8192 {
		return nil, "", "", domain.ErrExternalInput
	}
	dest := *req.URL
	dest.RawQuery, dest.ForceQuery = "", false
	if _, err := externalEndpoint(dest.String()); err != nil {
		return nil, "", "", domain.ErrExternalInput
	}
	req.Header.Set("Accept-Encoding", "identity")
	resp, err := g.Client.Do(req)
	if err != nil {
		return nil, "", "", domain.ErrExternalInput
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || resp.ContentLength > int64(limit) {
		return nil, "", "", domain.ErrExternalInput
	}
	if encoding := resp.Header.Get("Content-Encoding"); encoding != "" && encoding != "identity" {
		return nil, "", "", domain.ErrExternalInput
	}
	media := domain.ExternalMediaType(resp.Header.Get("Content-Type"))
	_, params, _ := mime.ParseMediaType(resp.Header.Get("Content-Disposition"))
	name := params["filename"]
	if name == "" {
		name, _ = url.PathUnescape(path.Base(req.URL.EscapedPath()))
	}
	if name == "" || name == "." || name == ".." || name == "/" || strings.ContainsAny(name, "/\\\x00\r\n") {
		name = "download"
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, int64(limit)+1))
	if err != nil || len(data) > limit {
		return nil, "", "", domain.ErrExternalInput
	}
	return data, name, media, nil
}
