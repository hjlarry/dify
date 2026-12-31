package adapter_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/langgenius/dify/go-api/internal/platform/outbound"
	"github.com/langgenius/dify/go-api/internal/provider/adapter"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

func TestMarketplaceSearchAndVersions(t *testing.T) {
	const id = "vendor/translator"
	key := id + ":1.0.0@" + strings.Repeat("a", 64)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.Header.Get("X-Dify-Version") != "1.21.1" || r.Header.Get("Content-Type") != "application/json" || r.Header.Get("X-Api-Key") != "" {
			t.Error(r.Method, r.Header)
		}
		var body domain.Object
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Error("invalid body")
			return
		}
		plugin := domain.Object{"plugin_id": id, "latest_package_identifier": key, "latest_version": "1.0.0", "status": "deleted", "alternative_plugin_id": "a/b", "deprecated_reason": "retired", "secret": "unused"}
		switch r.URL.Path {
		case "/api/v1/plugins/search/advanced":
			want := domain.Object{"page": float64(2), "page_size": float64(4), "query": "翻译", "category": "tool", "type": "plugin", "sort_by": "install_count", "sort_order": "DESC", "tags": []any{}, "exclude": []any{}}
			if !reflect.DeepEqual(body, want) {
				t.Error(body)
			}
			plugin["label"] = domain.Object{"en_US": "Translator"}
			plugin["brief"] = domain.Object{"zh_Hans": "翻译"}
			plugin["category"] = "tool"
			plugin["install_count"] = 0
			plugin["verification"] = domain.Object{"authorized_category": "partner", "secret": "unused"}
		case "/api/v1/plugins/batch":
			if !reflect.DeepEqual(body, domain.Object{"plugin_ids": []any{id}}) {
				t.Error(body)
			}
		default:
			t.Error(r.URL.Path)
			return
		}
		_ = json.NewEncoder(w).Encode(domain.Object{"data": domain.Object{"plugins": []any{plugin}, "total": 9}})
	}))
	defer server.Close()
	p := adapter.Packages{HTTP: server.Client(), MarketplaceURL: server.URL + "/"}
	page, err := p.Search(t.Context(), "翻译", "tool", 2, 4)
	if err != nil || page.Total != 9 || len(page.Plugins) != 1 {
		t.Fatal(page, err)
	}
	hit := page.Plugins[0]
	if hit.PluginID != id || hit.Identifier != key || hit.Version != "1.0.0" || hit.Label["en_US"] != "Translator" || hit.Brief["zh_Hans"] != "翻译" || hit.AuthorizedCategory == nil || *hit.AuthorizedCategory != "partner" || hit.InstallCount != 0 {
		t.Fatal(hit)
	}
	items, err := p.Latest(t.Context(), []string{id})
	if err != nil || !reflect.DeepEqual(items, []domain.PluginVersion{{PluginID: id, Identifier: key, Version: "1.0.0", Status: "deleted", Alternative: "a/b", DeprecatedReason: "retired"}}) {
		t.Fatal(items, err)
	}
}

func TestMarketplaceInvalidPages(t *testing.T) {
	for _, body := range []string{`{}`, `{"data":{"plugins":[]}}`, `{"data":{"total":0,"plugins":null}}`, `{"data":{"total":1,"plugins":[{"plugin_id":"unsolicited/row","latest_version":"1","latest_package_identifier":"unsolicited/row:1@a","status":"active"}]}}`} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) }))
		p := adapter.Packages{HTTP: server.Client(), MarketplaceURL: server.URL}
		_, err := p.Search(t.Context(), "", "", 1, 20)
		if !errors.Is(err, domain.ErrProtocol) {
			t.Error(body, err)
		}
		if !strings.Contains(body, "[]") {
			if _, err := p.Latest(t.Context(), []string{"vendor/tool"}); !errors.Is(err, domain.ErrProtocol) {
				t.Error(body, err)
			}
		}
		server.Close()
	}
}

type packageRoundTrip func(*http.Request) (*http.Response, error)

func (f packageRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestPackageDownloadBoundaries(t *testing.T) {
	const disconnected, denied = 0, -1
	t.Setenv("SSRF_DEFAULT_MAX_RETRIES", "")
	release := &domain.Release{Repo: "org/repo", Version: "v1", File: "demo.difypkg"}
	for _, tc := range []struct {
		name    string
		results []int
		want    error
		elapsed time.Duration
	}{
		{"backoff", []int{disconnected, 500, 503, 504}, &domain.PackageDownloadError{Status: 504}, 3500 * time.Millisecond},
		{"transport", []int{disconnected, disconnected, disconnected, disconnected}, &domain.PackageDownloadError{}, 3500 * time.Millisecond},
		{"last status", []int{500, 503, disconnected, disconnected}, &domain.PackageDownloadError{Status: 503}, 3500 * time.Millisecond},
		{"destination denied", []int{denied}, domain.ErrDaemon, 0},
		{"too large", []int{200}, domain.ErrInvalid, 0},
		{"cancelled backoff", []int{503}, context.DeadlineExceeded, time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := adapter.NewPackages("https://market.example")
				calls := 0
				p.HTTP.Transport = packageRoundTrip(func(r *http.Request) (*http.Response, error) {
					if r.Method != "GET" || r.URL.Host != "github.com" || calls >= len(tc.results) {
						t.Fatal("unexpected request", r.Method, r.URL, calls)
					}
					status := tc.results[calls]
					calls++
					switch status {
					case disconnected:
						return nil, io.ErrUnexpectedEOF
					case denied:
						return nil, outbound.ErrDestination
					default:
						return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader("too large"))}, nil
					}
				})
				timeout := time.Minute
				if tc.want == context.DeadlineExceeded {
					timeout = tc.elapsed
				}
				ctx, cancel := context.WithTimeout(t.Context(), timeout)
				defer cancel()
				start := time.Now()
				_, err := p.Download(ctx, "", release, 8)
				if !reflect.DeepEqual(err, tc.want) || calls != len(tc.results) || time.Since(start) != tc.elapsed {
					t.Fatal(calls, time.Since(start), err)
				}
			})
		})
	}
}
