package adapter

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/app/dsl"
	"github.com/langgenius/dify/go-api/internal/platform/errtext"
	"github.com/langgenius/dify/go-api/internal/platform/outbound"
)

var errFetch = errtext.New("Could not fetch the exported app")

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

func (f *Remote) Download(ctx context.Context, raw string, dst io.Writer, limit int64) (int64, error) {
	resource, err := rawURL(raw)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, resource, nil)
	if err != nil {
		return 0, errFetch
	}
	res, err := f.client.Do(req)
	if err != nil {
		return 0, errFetch
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return 0, errFetch
	}
	if limit <= 0 || res.ContentLength > limit {
		return 0, dsl.ErrSize
	}
	size, err := io.Copy(dst, io.LimitReader(res.Body, limit+1))
	if err != nil || size == 0 {
		return 0, errFetch
	}
	if size > limit {
		return 0, dsl.ErrSize
	}
	return size, nil
}
