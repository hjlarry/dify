package adapter

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func TestWebsiteKeyValidation(t *testing.T) {
	for _, test := range []struct{ provider, method, endpoint string }{
		{"firecrawl", "POST", "https://custom.example/instance/v1/crawl"},
		{"watercrawl", "GET", "https://custom.example/api/v1/core/crawl-requests/"},
		{"jinareader", "POST", "https://r.jina.ai"},
	} {
		p, _ := domain.LookupSource(test.provider)
		a, err := p.Website(domain.Object{"base_url": "https://custom.example/instance/"})
		if err != nil {
			t.Fatal(err)
		}
		a.Key = "private"
		for code, want := range map[int]error{200: nil, 201: domain.ErrBindingRejected, 401: domain.ErrBindingRejected, 429: domain.ErrBindingDown, 503: domain.ErrBindingDown} {
			c := CrawlClient{client: &http.Client{Transport: sourceRoundTrip(func(r *http.Request) (*http.Response, error) {
				if r.Method != test.method || r.URL.String() != test.endpoint {
					t.Fatal(r.Method, r.URL)
				}
				if deadline, ok := r.Context().Deadline(); !ok || time.Until(deadline) > 10*time.Second {
					t.Fatal("unbounded request")
				}
				if r.Method == "GET" {
					if r.Header.Get("X-Api-Key") != "private" {
						t.Fatal("key header")
					}
				} else {
					var payload domain.Object
					if r.Header.Get("Authorization") != "Bearer private" || json.NewDecoder(r.Body).Decode(&payload) != nil || payload["url"] != "https://example.com" {
						t.Fatal("bearer payload")
					}
					if test.provider == "firecrawl" && (payload["limit"] != float64(1) || domain.Child(payload["scrapeOptions"])["onlyMainContent"] != true) {
						t.Fatal(payload)
					}
				}
				return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader("private")), Request: r}, nil
			})}}
			if err := c.ValidateSourceKey(t.Context(), a); !errors.Is(err, want) {
				t.Fatal(code, err)
			}
		}
	}
}
