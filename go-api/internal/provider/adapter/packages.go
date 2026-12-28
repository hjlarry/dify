package adapter

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

// Packages is intentionally isolated from Client. Redirects must never receive
// a daemon API key and package downloads may only target public addresses.
type Packages struct {
	HTTP           *http.Client
	MarketplaceURL string
}

func (p Packages) Download(ctx context.Context, id string, release *domain.Release, limit int) ([]byte, error) {
	var target string
	if release != nil {
		if !release.Valid() {
			return nil, domain.ErrInvalid
		}
		target = "https://github.com/" + release.Repo + "/releases/download/" + release.Version + "/" + release.File
	} else {
		if !domain.ValidIdentifier(id) {
			return nil, domain.ErrInvalid
		}
		target = strings.TrimRight(p.MarketplaceURL, "/") + "/api/v1/plugins/download-url?unique_identifier=" + url.QueryEscape(id)
	}
	req, err := http.NewRequestWithContext(ctx, "GET", target, nil)
	if err != nil {
		return nil, domain.ErrInvalid
	}
	res, err := p.HTTP.Do(req)
	if err != nil {
		return nil, domain.ErrDaemon
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, domain.ErrDaemon
	}
	if res.ContentLength > int64(limit) {
		return nil, domain.ErrInvalid
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, int64(limit)+1))
	if err != nil {
		return nil, domain.ErrDaemon
	}
	if len(b) == 0 || len(b) > limit {
		return nil, domain.ErrInvalid
	}
	return b, nil
}

func (p Packages) Latest(ctx context.Context, ids []string) ([]string, error) {
	b, err := json.Marshal(domain.Object{"plugin_ids": ids})
	if err != nil {
		return nil, domain.ErrInvalid
	}
	req, err := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(p.MarketplaceURL, "/")+"/api/v1/plugins/batch", bytes.NewReader(b))
	if err != nil {
		return nil, domain.ErrInvalid
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Dify-Version", "1.21.1")
	res, err := p.HTTP.Do(req)
	if err != nil {
		return nil, domain.ErrDaemon
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, domain.ErrDaemon
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxBody+1))
	if err != nil {
		return nil, domain.ErrDaemon
	}
	var out struct {
		Data struct {
			Plugins []struct {
				ID string `json:"latest_package_identifier"`
			} `json:"plugins"`
		} `json:"data"`
	}
	if len(raw) > maxBody || json.Unmarshal(raw, &out) != nil || out.Data.Plugins == nil {
		return nil, domain.ErrProtocol
	}
	values := make([]string, 0, len(out.Data.Plugins))
	for _, v := range out.Data.Plugins {
		values = append(values, v.ID)
	}
	return values, nil
}
