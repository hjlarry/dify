package adapter

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/platform/outbound"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

// Packages is intentionally isolated from Client. Redirects must never receive
// a daemon API key and package downloads may only target public addresses.
type Packages struct {
	HTTP           *http.Client
	MarketplaceURL string
	Retries        int
}

func NewPackages(marketplaceURL string) *Packages {
	return &Packages{HTTP: outbound.NewClient(120 * time.Second), MarketplaceURL: marketplaceURL, Retries: config.SSRFMaxRetries()}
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
		target = p.packageURL(id)
	}
	req, err := http.NewRequestWithContext(ctx, "GET", target, nil)
	if err != nil {
		return nil, domain.ErrInvalid
	}
	// Only replay the package GET. Uploads, signature checks and installation
	// happen once, after a complete download.
	var lastResponse *domain.PackageDownloadError
	for attempt := 0; ; attempt++ {
		body, retry, err := p.download(req, limit)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if !retry {
			return body, err
		}
		if failure, ok := err.(*domain.PackageDownloadError); ok {
			lastResponse = failure
		}
		if attempt >= p.Retries {
			// A later connection failure must not hide the last upstream status.
			if lastResponse != nil {
				return nil, lastResponse
			}
			return nil, &domain.PackageDownloadError{}
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(500 * time.Millisecond << min(attempt, 6)):
		}
	}
}

func (p Packages) download(req *http.Request, limit int) ([]byte, bool, error) {
	res, err := p.HTTP.Do(req)
	if err != nil {
		return nil, !errors.Is(err, outbound.ErrDestination), domain.ErrDaemon
	}
	defer func() { _ = res.Body.Close() }()
	switch res.StatusCode {
	case http.StatusOK:
	case 429, 500, 502, 503, 504:
		return nil, true, &domain.PackageDownloadError{Status: res.StatusCode}
	default:
		return nil, false, &domain.PackageDownloadError{Status: res.StatusCode}
	}
	if res.ContentLength > int64(limit) {
		return nil, false, domain.ErrInvalid
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, int64(limit)+1))
	if err != nil {
		return nil, true, domain.ErrDaemon
	}
	if len(b) == 0 || len(b) > limit {
		return nil, false, domain.ErrInvalid
	}
	return b, false, nil
}

func (p Packages) packageURL(id string) string {
	return strings.TrimRight(p.MarketplaceURL, "/") + "/api/v1/plugins/download-url?unique_identifier=" + url.QueryEscape(id)
}

func (p Packages) marketplace(ctx context.Context, path string, body domain.Object, out any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return domain.ErrInvalid
	}
	req, err := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(p.MarketplaceURL, "/")+"/api/v1/plugins/"+path, bytes.NewReader(b))
	if err != nil {
		return domain.ErrInvalid
	}
	req.Header.Set("Content-Type", "application/json")
	return p.fetchManifest(req, out)
}

func (p Packages) fetchManifest(req *http.Request, out any) error {
	ctx, cancel := context.WithTimeout(req.Context(), 30*time.Second)
	defer cancel()
	req = req.WithContext(ctx)
	req.Header.Set("X-Dify-Version", "1.21.1")
	res, err := p.HTTP.Do(req)
	if err != nil {
		return domain.ErrDaemon
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return domain.ErrDaemon
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxBody+1))
	if err != nil {
		return domain.ErrDaemon
	}
	if len(raw) > maxBody || json.Unmarshal(raw, out) != nil {
		return domain.ErrProtocol
	}
	return nil
}

type marketplaceRelease struct {
	PluginID   string `json:"plugin_id"`
	Version    string `json:"latest_version"`
	Identifier string `json:"latest_package_identifier"`
}

func (p Packages) Latest(ctx context.Context, ids []string) ([]domain.PluginVersion, error) {
	if len(ids) == 0 {
		return []domain.PluginVersion{}, nil
	}
	var response struct {
		Data struct {
			Plugins []struct {
				marketplaceRelease
				Status           string `json:"status"`
				DeprecatedReason string `json:"deprecated_reason"`
				Alternative      string `json:"alternative_plugin_id"`
			} `json:"plugins"`
		} `json:"data"`
	}
	if err := p.marketplace(ctx, "batch", domain.Object{"plugin_ids": ids}, &response); err != nil {
		return nil, err
	}
	if response.Data.Plugins == nil {
		return nil, domain.ErrProtocol
	}
	want := make(map[string]bool, len(ids))
	for _, id := range ids {
		want[id] = true
	}
	versions := make([]domain.PluginVersion, 0, len(response.Data.Plugins))
	for _, v := range response.Data.Plugins {
		version := domain.PluginVersion{PluginID: v.PluginID, Version: v.Version, Identifier: v.Identifier, Status: v.Status, DeprecatedReason: v.DeprecatedReason, Alternative: v.Alternative}
		if !want[v.PluginID] || !version.Valid() {
			return nil, domain.ErrProtocol
		}
		delete(want, v.PluginID)
		versions = append(versions, version)
	}
	return versions, nil
}

func (p Packages) Search(ctx context.Context, query, category string, page, limit int) (domain.MarketplacePage, error) {
	var out domain.MarketplacePage
	var response struct {
		Data struct {
			Plugins []struct {
				marketplaceRelease
				Category     string            `json:"category"`
				Label        map[string]string `json:"label"`
				Brief        map[string]string `json:"brief"`
				Verification *struct {
					Category *string `json:"authorized_category"`
				} `json:"verification"`
				InstallCount *int64 `json:"install_count"`
			} `json:"plugins"`
			Total *int `json:"total"`
		} `json:"data"`
	}
	body := domain.Object{"page": page, "page_size": limit, "query": query, "category": category, "sort_by": "install_count", "sort_order": "DESC", "tags": []string{}, "exclude": []string{}, "type": "plugin"}
	if err := p.marketplace(ctx, "search/advanced", body, &response); err != nil {
		return out, err
	}
	data := response.Data
	if data.Plugins == nil || data.Total == nil || *data.Total < 0 {
		return out, domain.ErrProtocol
	}
	out.Total = *data.Total
	out.Plugins = make([]domain.MarketplacePlugin, 0, len(data.Plugins))
	for _, v := range data.Plugins {
		if v.PluginID == "" || v.Identifier == "" || v.Version == "" || v.Category == "" || v.Label == nil || v.Brief == nil || v.InstallCount == nil || v.Verification != nil && v.Verification.Category == nil {
			return domain.MarketplacePage{}, domain.ErrProtocol
		}
		hit := domain.MarketplacePlugin{PluginID: v.PluginID, Identifier: v.Identifier, Version: v.Version, Category: v.Category, Label: v.Label, Brief: v.Brief, InstallCount: *v.InstallCount}
		if v.Verification != nil {
			hit.AuthorizedCategory = v.Verification.Category
		}
		out.Plugins = append(out.Plugins, hit)
	}
	return out, nil
}

// UpgradeSnapshots reads the global snapshot once per scheduled window. A
// non-nil list requests just the plugins absent from the one-hour cache.
func (p Packages) UpgradeSnapshots(ctx context.Context, ids []string) ([]domain.UpgradeSnapshot, error) {
	if ids != nil {
		versions, err := p.Latest(ctx, ids)
		if err != nil {
			return nil, err
		}
		out := make([]domain.UpgradeSnapshot, 0, len(versions))
		for _, v := range versions {
			org, name, _ := strings.Cut(v.PluginID, "/")
			snapshot := domain.UpgradeSnapshot{Org: org, Name: name, PluginID: v.PluginID, Version: v.Version, Identifier: v.Identifier, PackageURL: p.packageURL(v.Identifier)}
			if snapshot.Valid() {
				out = append(out, snapshot)
			}
		}
		return out, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(p.MarketplaceURL, "/")+"/api/v1/dist/plugins/manifest.json", nil)
	if err != nil {
		return nil, domain.ErrInvalid
	}
	manifest := &struct {
		Plugins []domain.UpgradeSnapshot `json:"plugins"`
	}{Plugins: []domain.UpgradeSnapshot{}}
	if err := p.fetchManifest(req, &manifest); err != nil {
		return nil, err
	}
	if manifest == nil || manifest.Plugins == nil {
		return nil, domain.ErrProtocol
	}
	out := manifest.Plugins[:0]
	for _, v := range manifest.Plugins {
		v.PluginID = v.Org + "/" + v.Name
		if v.Org == "" || v.Name == "" || v.Version == "" || v.Identifier == "" || v.PackageURL == "" {
			return nil, domain.ErrProtocol
		}
		if v.Valid() {
			out = append(out, v)
		}
	}
	return out, nil
}
