package adapter

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/outbound"
)

func (f RemoteFiles) FetchImage(ctx context.Context, uri string) (domain.FileInput, error) {
	const maximum = 10 << 20
	var empty domain.FileInput
	req := remoteRequest(ctx, strings.TrimSpace(uri), http.MethodGet)
	if req == nil {
		return empty, identity.Reject(400, "remote_image_url_invalid", "Remote image URL is invalid.")
	}
	req.Header.Set("Accept", "image/webp,image/png,image/jpeg,image/gif;q=0.9,*/*;q=0.1")
	unavailable := identity.Reject(502, "remote_image_upstream_unavailable", "Remote image service is temporarily unavailable.")
	resp, err := f.client.Do(req)
	if err != nil {
		var dns *net.DNSError
		switch {
		case errors.Is(err, outbound.ErrDestination):
			return empty, identity.Reject(403, "remote_image_blocked", "Remote image access was blocked by network safety policy.")
		case errors.As(err, &dns) && dns.IsNotFound:
			return empty, identity.Reject(404, "remote_image_host_not_found", "Remote image host could not be resolved.")
		}
		return empty, unavailable
	}
	defer func() { _ = resp.Body.Close() }()
	switch status := resp.StatusCode; {
	case status == 404 || status == 410:
		return empty, identity.Reject(404, "remote_image_not_found", "Remote image was not found.")
	case status == 429:
		return empty, identity.Reject(429, "remote_image_rate_limited", "Remote image service rate limited the request.")
	case status == 408 || status == 425 || status >= 500:
		return empty, unavailable
	case status < 200 || status >= 300:
		return empty, identity.Reject(422, "remote_image_request_rejected", "Remote image request was rejected.")
	}
	tooLarge := identity.Reject(413, "remote_image_too_large", "Remote image exceeds the configured size limit.")
	if resp.ContentLength > maximum {
		return empty, tooLarge
	}
	if enc := strings.TrimSpace(strings.Join(resp.Header.Values("Content-Encoding"), ",")); enc != "" && !strings.EqualFold(enc, "identity") {
		return empty, identity.Reject(415, "remote_image_content_unsupported", "Remote image response encoding is not supported.")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maximum+1))
	if len(data) > maximum {
		return empty, tooLarge
	}
	if err != nil {
		return empty, unavailable
	}
	if len(data) == 0 {
		return empty, identity.Reject(422, "remote_image_empty", "Remote image is empty.")
	}
	mime := domain.DetectQueryImage(data)
	if mime == "" {
		return empty, identity.Reject(415, "remote_image_content_unsupported", "Remote image content is not supported.")
	}
	return domain.FileInput{Media: mime, Data: data}, nil
}
