package adapter

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func remoteCount(raw any, fallback int) (int, error) {
	if raw == nil {
		return fallback, nil
	}
	v, ok := raw.(float64)
	if !ok || v < 0 || v != float64(int(v)) {
		return 0, badCrawl
	}
	return int(v), nil
}
func firePage(item domain.Object) (domain.SourcePage, error) {
	meta := domain.Child(item["metadata"])
	if meta == nil {
		return domain.SourcePage{}, badPage
	}
	return asPage(meta, domain.Object{"url": meta["sourceURL"], "markdown": item["markdown"]}, "url", "markdown")
}

func (c *CrawlClient) fireProgress(ctx context.Context, a domain.WebAccess, p *domain.CrawlProgress) error {
	path := a.Base + "/v2/crawl/" + p.Job
	data, err := c.call(ctx, a, path, nil)
	if err != nil {
		return err
	}
	p.Status = domain.Text(data["status"])
	switch p.Status {
	case "active", "pending", "processing", "running", "scraping", "completed", "error", "failed", "cancelled", "canceled":
	default:
		return badCrawl
	}
	if p.Total, err = remoteCount(data["total"], 0); err != nil {
		return err
	}
	if p.Current, err = remoteCount(data["completed"], 0); err != nil {
		return err
	}
	if p.Status != "completed" {
		return nil
	}
	if p.Total <= 0 {
		return domain.Invalid("Failed to check crawl status. Error: No page found")
	}
	seen := map[string]bool{path: true}
	remaining := pageLimit
	for {
		items, ok := data["data"].([]any)
		if !ok {
			return badCrawl
		}
		for _, v := range items {
			item := domain.Child(v)
			if _, ok := item["markdown"]; !ok || item["metadata"] == nil {
				continue
			}
			page, err := firePage(item)
			if err != nil {
				return err
			}
			if !appendPage(p, page, &remaining) {
				return badCrawl
			}
		}
		if data["next"] == nil || data["next"] == "" || len(seen) >= p.Total {
			return nil
		}
		// A pagination link must never take the bearer token to another server.
		next := domain.Text(data["next"])
		u, err := url.Parse(next)
		if err != nil || u.User != nil || u.Scheme+"://"+u.Host+u.EscapedPath() != path || seen[next] || len(seen) >= 10000 {
			return badCrawl
		}
		seen[next] = true
		if data, err = c.call(ctx, a, next, nil); err != nil {
			return err
		}
	}
}

func (c *CrawlClient) jinaProgress(ctx context.Context, a domain.WebAccess, p *domain.CrawlProgress) error {
	data, err := c.call(ctx, a, jinaStatus, domain.Object{"taskId": p.Job})
	if err != nil {
		return err
	}
	p.Status = domain.Text(data["status"])
	switch p.Status {
	case "active", "pending", "processing", "running", "completed", "failed", "cancelled":
	default:
		return badCrawl
	}
	if v, ok := data["urls"]; ok {
		urls, ok := v.([]any)
		if !ok {
			return badCrawl
		}
		p.Total = len(urls)
	}
	for _, field := range []string{"processed", "failed"} {
		if v, ok := data[field]; ok {
			values, ok := v.(domain.Object)
			if !ok {
				return badCrawl
			}
			p.Current += len(values)
		}
	}
	duration, ok := data["duration"].(float64)
	if !ok && data["duration"] != nil {
		return badCrawl
	}
	p.Time = duration / 1000
	if p.Status != "completed" {
		return nil
	}
	keys := slices.Sorted(maps.Keys(domain.Child(data["processed"])))
	result, err := c.call(ctx, a, jinaStatus, domain.Object{"taskId": p.Job, "urls": keys})
	if err != nil {
		return err
	}
	pages := domain.Child(result["processed"])
	if pages == nil {
		return badCrawl
	}
	remaining := pageLimit
	for _, key := range keys {
		v := domain.Child(domain.Child(pages[key])["data"])
		page, err := asPage(v, v, "url", "content")
		if err != nil {
			return err
		}
		if !appendPage(p, page, &remaining) {
			return badCrawl
		}
	}
	return nil
}

func waterPayload(target string, spider, page domain.Object) domain.Object {
	return domain.Object{"url": target, "options": domain.Object{"spider_options": spider, "page_options": page, "plugin_options": domain.Object{}}}
}
func waterPage(raw domain.Object) (domain.SourcePage, error) {
	body := domain.Child(raw["result"])
	if body == nil {
		return domain.SourcePage{}, badPage
	}
	meta := domain.Child(body["metadata"])
	if title := meta["og:title"]; title != nil && title != "" {
		meta["title"] = title
	}
	return asPage(meta, domain.Object{"url": raw["url"], "markdown": body["markdown"]}, "url", "markdown")
}
func (c *CrawlClient) waterProgress(ctx context.Context, a domain.WebAccess, p *domain.CrawlProgress) error {
	path := a.Base + waterBase + p.Job + "/"
	data, err := c.call(ctx, a, path, nil)
	if err != nil {
		return err
	}
	if data["uuid"] != p.Job {
		return domain.ErrCrawlJob
	}
	switch data["status"] {
	case "new", "running":
		p.Status = "active"
	case "finished":
		p.Status = "completed"
	case "canceling", "canceled", "failed":
		p.Status = "error"
	default:
		return badCrawl
	}
	opts := domain.Child(domain.Child(data["options"])["spider_options"])
	if p.Total, err = remoteCount(opts["page_limit"], 1); err != nil {
		return err
	}
	if p.Current, err = remoteCount(data["number_of_documents"], 0); err != nil {
		return err
	}
	p.Time = 0
	if data["duration"] != nil && data["duration"] != "" {
		t, err := time.Parse("15:04:05", domain.Text(data["duration"]))
		if err != nil {
			return badCrawl
		}
		p.Time = float64(3600*t.Hour()+60*t.Minute()+t.Second()) + float64(t.Nanosecond())/1e9
	}
	if p.Status != "completed" {
		return nil
	}
	remaining := pageLimit
	for i := 1; i <= 10000; i++ {
		raw, err := c.call(ctx, a, fmt.Sprintf("%sresults/?prefetched=true&page=%d&page_size=100", path, i), nil)
		if err != nil {
			return err
		}
		results, ok := raw["results"].([]any)
		if _, hasNext := raw["next"]; !ok || !hasNext {
			return badCrawl
		}
		for _, r := range results {
			page, err := waterPage(domain.Child(r))
			if err != nil {
				return err
			}
			if !appendPage(p, page, &remaining) {
				return badCrawl
			}
		}
		if raw["next"] == nil || len(results) == 0 {
			return nil
		}
	}
	return badCrawl
}

func (c *CrawlClient) waterScrape(ctx context.Context, a domain.WebAccess, target string) (domain.SourcePage, error) {
	var page domain.SourcePage
	started, err := c.call(ctx, a, a.Base+waterBase, waterPayload(target, domain.Object{}, domain.Object{}))
	if err != nil {
		return page, err
	}
	job := domain.Text(started["uuid"])
	if !domain.ValidCrawlID(job) {
		return page, domain.ErrCrawlJob
	}
	resp, err := c.request(ctx, a, a.Base+waterBase+job+"/status/?prefetched=true", nil)
	if err != nil {
		return page, err
	}
	defer func() { _ = resp.Body.Close() }()
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		return page, badCrawl
	}
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(nil, pageLimit)
	for sc.Scan() {
		line, ok := strings.CutPrefix(sc.Text(), "data:")
		if !ok {
			continue
		}
		var event domain.Object
		if json.Unmarshal([]byte(line), &event) != nil {
			return page, badCrawl
		}
		if event["type"] == "result" {
			return waterPage(domain.Child(event["data"]))
		}
	}
	return page, badCrawl
}

// Bound the aggregate as well as each individual page of a remote job.
func appendPage(p *domain.CrawlProgress, page domain.SourcePage, remaining *int) bool {
	*remaining -= 64
	for _, v := range []*string{page.URL, page.Title, page.Description, page.Markdown} {
		if v != nil {
			*remaining -= len(*v)
		}
	}
	if *remaining < 0 {
		return false
	}
	p.Pages = append(p.Pages, page)
	return true
}
