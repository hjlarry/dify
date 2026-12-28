package adapter

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

type sourceRoundTrip func(*http.Request) (*http.Response, error)

func (f sourceRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func sourceTransport(t *testing.T, reply func(*http.Request, domain.Object) string) *http.Client {
	return &http.Client{Transport: sourceRoundTrip(func(r *http.Request) (*http.Response, error) {
		var m domain.Object
		if r.Method == "POST" && json.NewDecoder(r.Body).Decode(&m) != nil {
			t.Fatal("not JSON")
		}
		data := reply(r, m)
		header := http.Header{"Content-Type": []string{"application/json"}}
		if strings.HasPrefix(data, "data:") {
			header.Set("Content-Type", "text/event-stream")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(data)), Header: header, Request: r}, nil
	})}
}
func TestWebsiteProviderProtocols(t *testing.T) {
	const target = "https://docs.test/"
	ctx := t.Context()
	for _, name := range []string{"firecrawl", "watercrawl", "jinareader"} {
		t.Run(name, func(t *testing.T) {
			p, _ := domain.LookupSource(name)
			a, err := p.Website(domain.Object{p.Secret: "token"})
			if err != nil {
				t.Fatal(err)
			}
			n := 0
			client := CrawlClient{client: sourceTransport(t, func(r *http.Request, m domain.Object) string {
				n++
				if name == "watercrawl" {
					if r.Header.Get("x-api-key") != "token" {
						t.Fatal("api key")
					}
				} else if r.Header.Get("Authorization") != "Bearer token" {
					t.Fatal("authorization")
				}
				switch r.URL.String() {
				case "https://api.firecrawl.dev/v2/crawl":
					if m["url"] != target || m["limit"] != 2.0 || m["includePaths"].([]any)[1] != "/b" || domain.Child(m["scrapeOptions"])["onlyMainContent"] != true {
						t.Fatal(m)
					}
					return `{"id":"j"}`
				case "https://api.firecrawl.dev/v2/crawl/j":
					return `{"status":"completed","total":2,"completed":2,"data":[{"metadata":{"sourceURL":"https://docs.test/"},"markdown":"alpha"}],"next":"https://api.firecrawl.dev/v2/crawl/j?skip=1"}`
				case "https://api.firecrawl.dev/v2/crawl/j?skip=1":
					return `{"data":[{"metadata":{"sourceURL":"https://docs.test/b"},"markdown":"beta"}]}`
				case "https://api.firecrawl.dev/v2/scrape":
					if m["onlyMainContent"] != true {
						t.Fatal(m)
					}
					return `{"data":{"metadata":{"sourceURL":"https://docs.test/"},"markdown":"fresh"}}`
				case "https://app.watercrawl.dev" + waterBase:
					if m["url"] != target {
						t.Fatal(m)
					}
					if n == 1 && domain.Child(domain.Child(m["options"])["spider_options"])["max_depth"] != 3.0 {
						t.Fatal(m)
					}
					return `{"uuid":"j"}`
				case "https://app.watercrawl.dev" + waterBase + "j/":
					return `{"status":"finished","uuid":"j","duration":"00:01:02.25","number_of_documents":2,"options":{"spider_options":{"page_limit":2}}}`
				case "https://app.watercrawl.dev" + waterBase + "j/results/?prefetched=true&page=1&page_size=100":
					return `{"results":[{"url":"https://docs.test/","result":{"metadata":{"og:title":"Title"},"markdown":"alpha"}},{"url":"https://docs.test/b","result":{"markdown":"beta"}}],"next":null}`
				case "https://app.watercrawl.dev" + waterBase + "j/status/?prefetched=true":
					return `data: {"type":"queued"}
data: {"type":"result","data":{"url":"https://docs.test/","result":{"markdown":"fresh"}}}
`
				case jinaStatus:
					if m["taskId"] != "j" {
						t.Fatal(m)
					}
					if m["urls"] == nil {
						return `{"code":200,"data":{"taskId":"j","status":"completed","urls":["a","b"],"processed":{"b":true,"a":true},"duration":62250}}`
					}
					return `{"code":200,"data":{"_id":"j","processed":{"a":{"data":{"url":"https://docs.test/","content":"alpha"}},"b":{"data":{"url":"https://docs.test/b","content":"beta"}}}}}`
				case "https://adaptivecrawl-kir3wx7b3a-uc.a.run.app":
					if m["useSitemap"] != false || m["maxPages"] != 2.0 {
						t.Fatal(m)
					}
					return `{"code":200,"data":{"taskId":"j"}}`
				case "https://r.jina.ai/" + target:
					return `{"code":200,"data":{"url":"https://docs.test/","content":"fresh","added":1}}`
				}
				t.Fatal(r.URL)
				return ""
			})}
			opts, err := (domain.CrawlCommand{Provider: name, URL: target, Options: domain.Object{"crawl_sub_pages": true, "only_main_content": true, "max_depth": 3, "use_sitemap": false, "includes": "/a,/b", "limit": 2}}).Parse()
			if err != nil {
				t.Fatal(err)
			}
			started, err := client.Start(ctx, a, target, opts)
			if err != nil || started.Job != "j" || started.Status != "active" {
				t.Fatal(started, err)
			}
			s, err := client.Progress(ctx, a, started.Job)
			if err != nil || s.Status != "completed" || s.Current != 2 || s.Total != 2 || len(s.Pages) != 2 || *s.Pages[0].Markdown != "alpha" || *s.Pages[1].Markdown != "beta" {
				t.Fatal(s, err)
			}
			if name != "firecrawl" && s.Time != 62.25 {
				t.Fatal(s.Time)
			}
			page, err := client.Scrape(ctx, a, target, true)
			if err != nil || *page.Markdown != "fresh" {
				t.Fatal(page, err)
			}
			if name == "jinareader" {
				got, err := client.Start(ctx, a, target, domain.CrawlOptions{})
				if err != nil || got.Job != "" || got.Page["added"] != 1.0 {
					t.Fatal(got, err)
				}
			}
		})
	}
}
func TestCrawlResponsesFailClosed(t *testing.T) {
	for _, tc := range []struct{ name, reply string }{
		{"firecrawl", `{"status":"completed","total":2,"data":[],"next":"https://other.test/v2/crawl/one"}`},
		{"firecrawl", `{"status":"completed","total":1,"data":[{"metadata":{"title":3},"markdown":"not text"}]}`},
		{"watercrawl", `{"status":"running","uuid":"other"}`},
		{"jinareader", `{"code":200,"data":{"_id":"other","status":"active"}}`},
	} {
		p, _ := domain.LookupSource(tc.name)
		a, _ := p.Website(domain.Object{p.Secret: "credential"})
		calls := 0
		c := CrawlClient{client: sourceTransport(t, func(*http.Request, domain.Object) string { calls++; return tc.reply })}
		if _, err := c.Progress(t.Context(), a, "one"); err == nil || calls != 1 {
			t.Fatal(tc, calls, err)
		}
	}
	if _, err := NewCrawlClient().Progress(t.Context(), domain.WebAccess{Provider: "firecrawl", Base: "http://127.0.0.1:1000"}, "blocked"); err == nil {
		t.Fatal("private target")
	}
}
