package adapter

import (
	"encoding/json"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
)

const notionPage = "01f5e00a-1100-4773-b110-000000000000"

func TestNotionExtractionParity(t *testing.T) {
	// Python NotionExtractor.extract, with httpx returning the same page bodies.
	var fixture struct {
		Pages map[string]json.RawMessage
		Text  map[string]string
	}
	b, err := os.ReadFile("testdata/notion.json")
	if err != nil || json.Unmarshal(b, &fixture) != nil {
		t.Fatal(err)
	}
	requests := 0
	n := NotionClient{client: sourceTransport(t, func(r *http.Request, m domain.Object) string {
		if r.Header.Get("Authorization") != "Bearer synthetic" || r.URL.Host != "api.notion.com" || r.Header.Get("Notion-Version") != "2022-06-28" {
			t.Fatal("invalid request")
		}
		if strings.HasPrefix(r.URL.Path, "/v1/pages/") {
			return `{"last_edited_time":"2025-01-01"}`
		}
		path := r.URL.RequestURI()
		if strings.Contains(path, "databases") != (r.Method == "POST") {
			t.Fatal(r.Method, path)
		}
		if cursor, ok := m["start_cursor"].(string); ok {
			path += "?start_cursor=" + url.QueryEscape(cursor)
		}
		requests++
		if fixture.Pages[path] == nil {
			t.Fatal(path)
		}
		return string(fixture.Pages[path])
	})}
	for _, kind := range []string{"page", "database"} {
		got, err := n.Extract(t.Context(), "synthetic", notionPage, kind)
		if err != nil || got != fixture.Text[kind] {
			t.Fatalf("got %q want %q err %v", got, fixture.Text[kind], err)
		}
	}
	if requests != len(fixture.Pages) {
		t.Fatal(requests)
	}
	got, err := n.LastEdited(t.Context(), "synthetic", notionPage, "page")
	if err != nil || got != "2025-01-01" {
		t.Fatal(got, err)
	}
}
func TestNotionNeverReturnsPartialData(t *testing.T) {
	for _, reply := range []string{`{"results":[]}`, `{"results":[],"next_cursor":"loop"}`, `{"results":null}`} {
		n := NotionClient{client: sourceTransport(t, func(r *http.Request, _ domain.Object) string {
			if r.URL.Query().Get("start_cursor") == "" {
				return `{"results":[{"type":"paragraph","paragraph":{"rich_text":[{"plain_text":"partial"}]}}],"next_cursor":"loop"}`
			}
			return reply
		})}
		if got, err := n.Extract(t.Context(), "synthetic", notionPage, "page"); err == nil || got != "" {
			t.Fatal(got, err)
		}
	}
}
