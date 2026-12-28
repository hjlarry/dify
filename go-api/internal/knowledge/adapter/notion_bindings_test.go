package adapter

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func TestLegacyNotionGrant(t *testing.T) {
	for _, internal := range []bool{false, true} {
		var exchanges, users, searches int
		n := NotionClient{client: &http.Client{Transport: sourceRoundTrip(func(r *http.Request) (*http.Response, error) {
			if r.URL.Host != "api.notion.com" {
				t.Fatal("wrong host")
			}
			var body string
			if r.URL.Path == "/v1/oauth/token" {
				exchanges++
				user, secret, ok := r.BasicAuth()
				if !ok || user != "example" || secret != "secret" || r.FormValue("code") != "a&b" || r.FormValue("redirect_uri") != "https://example/callback" || r.FormValue("grant_type") != "authorization_code" {
					t.Fatal("exchange protocol")
				}
				body = `{"workspace_name":"team","workspace_id":"ext","access_token":"notion-value","other":"hidden"}`
			} else {
				if r.Header.Get("Authorization") != "Bearer notion-value" || r.Header.Get("Notion-Version") != "2022-06-28" {
					t.Fatal("notion headers")
				}
				switch r.URL.Path {
				case "/v1/users/me":
					users++
					body = `{"object":"user","type":"bot","bot":{"workspace_name":"team"}}`
				case "/v1/search":
					searches++
					var m domain.Object
					if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&m) != nil {
						t.Fatal("search body")
					}
					if m["filter"].(domain.Object)["value"] == "database" {
						body = `{"results":[{"id":"db","title":[],"parent":{"type":"page_id","page_id":"p"}}]}`
					} else if m["start_cursor"] == "next" {
						body = `{"results":[{"id":"q","icon":{"type":"emoji","emoji":"✨"},"parent":{"type":"workspace","workspace":true}}]}`
					} else {
						body = `{"results":[{"id":"p","properties":{"Name":{"title":[{"plain_text":"first"}]}},"parent":{"type":"block_id","block_id":"` + notionPage + `"},"icon":{"type":"external","external":{"url":"/a.svg"}}}],"has_more":true,"next_cursor":"next"}`
					}
				case "/v1/blocks/" + notionPage:
					body = `{"parent":{"type":"page_id","page_id":"ancestor"}}`
				default:
					t.Fatal(r.URL.Path)
				}
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
		})}}
		g := domain.NotionGrant{Client: "example", Secret: "secret", Code: "a&b", Redirect: "https://example/callback", Tenant: "workspace"}
		if internal {
			g.Internal = "notion-value"
		}
		b, err := n.BindNotion(t.Context(), g)
		if err != nil || b.Token != "notion-value" || b.Workspace["workspace_name"] != "team" || b.Workspace["other"] != nil || b.Workspace["access_token"] != nil {
			t.Fatal("authorization", err)
		}
		if got := b.Workspace["workspace_id"]; internal && got != "workspace" || !internal && got != "ext" {
			t.Fatal(got)
		}
		info, err := n.SyncNotion(t.Context(), b)
		if err != nil || info["total"] != 3 || searches != 6 || exchanges+users != 1 || internal != (users == 1) {
			t.Fatal("refresh", err)
		}
		pages := info["pages"].([]domain.Object)
		if len(pages) != 3 || pages[0]["page_name"] != "first" || pages[0]["parent_id"] != "ancestor" || pages[0]["page_icon"].(domain.Object)["url"] != "https://www.notion.so/a.svg" || pages[1]["parent_id"] != "root" || pages[2]["page_name"] != "Untitled" || pages[2]["type"] != "database" {
			t.Fatal(pages)
		}
	}
}

func TestLegacyNotionSyncRejectsCycles(t *testing.T) {
	for _, body := range []string{
		`{"results":[],"has_more":true,"next_cursor":"repeated"}`,
		`{"results":[],"has_more":true}`,
		`{"results":[{"id":"p","parent":{"type":"block_id","block_id":"` + notionPage + `"}}],"parent":{"type":"block_id","block_id":"` + notionPage + `"}}`,
	} {
		calls := 0
		n := NotionClient{client: sourceTransport(t, func(_ *http.Request, _ domain.Object) string { calls++; return body })}
		if info, err := n.SyncNotion(t.Context(), domain.NotionBinding{Token: "demo"}); err == nil || info != nil || calls > 2 {
			t.Fatal("partial sync or unbounded calls", err, calls)
		}
	}
}
