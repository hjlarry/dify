package adapter

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/outbound"
)

type CrawlClient struct{ client *http.Client }

func NewCrawlClient() *CrawlClient { return &CrawlClient{client: outbound.NewClient(90 * time.Second)} }

var badPage = domain.Invalid("Invalid crawled page")
var badCrawl = domain.Invalid("Invalid crawl status response")

const waterBase = "/api/v1/core/crawl-requests/"
const jinaStatus = "https://adaptivecrawlstatus-kir3wx7b3a-uc.a.run.app"
const pageLimit = 64 << 20

func (c *CrawlClient) send(ctx context.Context, a domain.WebAccess, path string, body domain.Object) (*http.Response, error) {
	method := "GET"
	var payload []byte
	if body != nil {
		var err error
		method = "POST"
		if payload, err = json.Marshal(body); err != nil {
			return nil, badCrawl
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, path, bytes.NewReader(payload))
	if err != nil {
		return nil, badCrawl
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	if a.Provider == "watercrawl" {
		if a.Key == "" {
			return nil, domain.Invalid("No API key provided")
		}
		req.Header.Set("x-api-key", a.Key)
		req.Header.Set("User-Agent", "WaterCrawl-Plugin")
		req.Header.Set("Accept-Language", "en-US")
	} else if strings.TrimSpace(a.Key) != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(a.Key))
	} else if a.Provider == "firecrawl" && a.Base == "https://api.firecrawl.dev" {
		return nil, domain.Invalid("No API key provided")
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, domain.Invalid("Failed to reach the website provider.")
	}
	return resp, nil
}
func (c *CrawlClient) request(ctx context.Context, a domain.WebAccess, path string, body domain.Object) (*http.Response, error) {
	resp, err := c.send(ctx, a, path, body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_ = resp.Body.Close()
		return nil, domain.Invalid(fmt.Sprintf("Crawl request failed. Status code: %d", resp.StatusCode))
	}
	return resp, nil
}
func (c *CrawlClient) call(ctx context.Context, a domain.WebAccess, path string, body domain.Object) (domain.Object, error) {
	resp, err := c.request(ctx, a, path, body)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(resp.Body, pageLimit+1))
	var raw domain.Object
	if err != nil || len(b) > pageLimit || json.Unmarshal(b, &raw) != nil || raw == nil {
		return nil, badCrawl
	}
	if a.Provider == "jinareader" {
		data := domain.Child(raw["data"])
		if raw["code"] != float64(200) || len(data) == 0 {
			return nil, domain.Invalid("Jina Reader failed to crawl the page.")
		}
		if job := domain.Text(body["taskId"]); job != "" {
			for _, key := range []string{"taskId", "_id"} {
				if id := data[key]; id != nil && id != job {
					return nil, domain.ErrCrawlJob
				}
			}
		}
		return data, nil
	}
	return raw, nil
}

func (c *CrawlClient) Start(ctx context.Context, a domain.WebAccess, target string, o domain.CrawlOptions) (domain.CrawlStart, error) {
	out := domain.CrawlStart{Status: "active"}
	var path, key string
	var payload domain.Object
	switch a.Provider {
	case "firecrawl":
		path, key = a.Base+"/v2/crawl", "id"
		payload = domain.Object{"url": target, "includePaths": o.Includes, "excludePaths": o.Excludes, "limit": o.Limit, "scrapeOptions": domain.Object{"onlyMainContent": o.Main}}
		if o.Prompt != nil && o.Prompt != "" {
			payload["prompt"] = o.Prompt
		}
	case "watercrawl":
		path, key = a.Base+waterBase, "uuid"
		spider := domain.Object{"max_depth": o.Depth, "page_limit": o.Limit, "allowed_domains": []string{}, "include_paths": o.Includes, "exclude_paths": o.Excludes}
		page := domain.Object{"exclude_tags": []string{}, "include_tags": []string{}, "wait_time": 1000, "include_html": false, "only_main_content": o.Main, "include_links": false, "timeout": 15000, "accept_cookies_selector": "#cookies-accept", "locale": "en-US", "actions": []string{}}
		payload = waterPayload(target, spider, page)
	case "jinareader":
		if !o.Sub {
			data, err := c.call(ctx, a, "https://r.jina.ai/"+target, nil)
			if err != nil {
				return out, err
			}
			if _, err = asPage(data, data, "url", "content"); err != nil {
				return out, err
			}
			out.Page = data
			return out, nil
		}
		path, key = a.Base, "taskId"
		payload = domain.Object{"url": target, "maxPages": o.Limit, "useSitemap": o.UseSitemap}
	default:
		return out, badCrawl
	}
	result, err := c.call(ctx, a, path, payload)
	if err != nil {
		return out, err
	}
	out.Job = domain.Text(result[key])
	if !domain.ValidCrawlID(out.Job) {
		return out, domain.ErrCrawlJob
	}
	return out, nil
}

func asPage(meta, data domain.Object, urlKey, contentKey string) (domain.SourcePage, error) {
	var p domain.SourcePage
	if data == nil {
		return p, badPage
	}
	for dst, raw := range map[**string]any{&p.URL: data[urlKey], &p.Title: meta["title"], &p.Description: meta["description"], &p.Markdown: data[contentKey]} {
		if raw == nil {
			continue
		}
		x, ok := raw.(string)
		if !ok {
			return p, badPage
		}
		*dst = &x
	}
	return p, nil
}

func (c *CrawlClient) Progress(ctx context.Context, a domain.WebAccess, job string) (domain.CrawlProgress, error) {
	p := domain.CrawlProgress{Job: job, Pages: []domain.SourcePage{}}
	if !domain.ValidCrawlID(job) {
		return p, domain.ErrCrawlJob
	}
	var err error
	switch a.Provider {
	case "firecrawl":
		err = c.fireProgress(ctx, a, &p)
	case "watercrawl":
		err = c.waterProgress(ctx, a, &p)
	case "jinareader":
		err = c.jinaProgress(ctx, a, &p)
	default:
		err = badCrawl
	}
	return p, err
}

func (c *CrawlClient) Scrape(ctx context.Context, a domain.WebAccess, target string, main bool) (domain.SourcePage, error) {
	var page domain.SourcePage
	switch a.Provider {
	case "jinareader":
		data, err := c.call(ctx, a, "https://r.jina.ai/"+target, nil)
		if err != nil {
			return page, err
		}
		return asPage(data, data, "url", "content")
	case "watercrawl":
		return c.waterScrape(ctx, a, target)
	case "firecrawl":
		raw, err := c.call(ctx, a, a.Base+"/v2/scrape", domain.Object{"url": target, "formats": []string{"markdown"}, "onlyMainContent": main, "timeout": 30000})
		if err != nil {
			return page, err
		}
		return firePage(domain.Child(raw["data"]))
	}
	return page, badCrawl
}

func (c *CrawlClient) ValidateSourceKey(ctx context.Context, a domain.WebAccess) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var path string
	var body domain.Object
	switch a.Provider {
	case "watercrawl":
		path = a.Base + waterBase
	case "firecrawl":
		path = a.Base + "/v1/crawl"
		body = domain.Object{"url": "https://example.com", "limit": 1, "includePaths": []string{}, "excludePaths": []string{}, "scrapeOptions": domain.Object{"onlyMainContent": true}}
	case "jinareader":
		path = "https://r.jina.ai"
		body = domain.Object{"url": "https://example.com"}
	default:
		return domain.ErrBindingProvider
	}
	resp, err := c.send(ctx, a, path, body)
	if err != nil {
		return domain.ErrBindingDown
	}
	defer func() { _ = resp.Body.Close() }()
	// Providers may echo the submitted key in a validation error.
	if resp.StatusCode == 429 || resp.StatusCode >= 500 {
		return domain.ErrBindingDown
	}
	if resp.StatusCode != 200 {
		return domain.ErrBindingRejected
	}
	return nil
}
