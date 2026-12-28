package adapter

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/app/dsl"
	"github.com/langgenius/dify/go-api/internal/platform/outbound"
)

var errFetch = errors.New("Could not fetch the exported app")

type Remote struct{ client *http.Client }

func NewRemote() *Remote { return &Remote{client: outbound.NewClient(20 * time.Second)} }

func rawURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.User != nil {
		return "", errFetch
	}
	if u.Scheme == "https" && u.Host == "github.com" && (strings.HasSuffix(u.Path, ".yml") || strings.HasSuffix(u.Path, ".yaml") || strings.HasSuffix(u.Path, ".ifpkg")) {
		parts := strings.SplitN(u.Path, "/", 5)
		if len(parts) == 5 && parts[1] != "" && parts[2] != "" && parts[3] == "blob" && parts[4] != "" {
			u.Host = "raw.githubusercontent.com"
			u.Path = "/" + parts[1] + "/" + parts[2] + "/" + parts[4]
			u.RawPath = ""
		}
	}
	return u.String(), nil
}

func (f *Remote) Download(ctx context.Context, raw string, archive bool) ([]byte, error) {
	resource, err := rawURL(raw)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, resource, nil)
	if err != nil {
		return nil, errFetch
	}
	res, err := f.client.Do(req)
	if err != nil {
		return nil, errFetch
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, errFetch
	}
	limit := int64(dsl.MaxSize)
	if archive {
		limit += 1 << 20
	}
	if res.ContentLength > limit {
		return nil, dsl.ErrSize
	}
	payload, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || len(payload) == 0 {
		return nil, errFetch
	}
	if int64(len(payload)) > limit {
		return nil, dsl.ErrSize
	}
	return payload, nil
}
