package knowledge_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

type crawlFixture struct{ calls atomic.Int32 }

const sourceURL = "https://docs.test/知识库"

func (f *crawlFixture) Start(ctx context.Context, a domain.WebAccess, target string, o domain.CrawlOptions) (domain.CrawlStart, error) {
	if a.Provider == "jinareader" && !o.Sub {
		return domain.CrawlStart{Status: "active", Page: object{"content": "one"}}, nil
	}
	return domain.CrawlStart{Status: "active", Job: "job-a"}, nil
}
func (f *crawlFixture) Progress(ctx context.Context, a domain.WebAccess, job string) (domain.CrawlProgress, error) {
	f.calls.Add(1)
	if job != "job-a" && job != "remote" {
		return domain.CrawlProgress{}, errors.New("private error detail")
	}
	link, content := sourceURL, "旧资料"
	return domain.CrawlProgress{Status: "completed", Total: 1, Current: 1, Job: job, Pages: []domain.SourcePage{{URL: &link, Markdown: &content}}}, nil
}
func (*crawlFixture) Scrape(ctx context.Context, a domain.WebAccess, link string, main bool) (domain.SourcePage, error) {
	body := "全部"
	if main {
		body = "正文"
	}
	return domain.SourcePage{URL: &link, Markdown: &body}, nil
}
func websiteSource(name, job string, links ...string) object {
	return object{"info_list": object{"data_source_type": "website_crawl", "website_info_list": object{"provider": name, "job_id": job, "urls": links, "provider_instance_id": "untrusted"}}}
}
func TestWebsiteSourceLifecycle(t *testing.T) {
	c := setup(t)
	ctx := t.Context()
	fake := &crawlFixture{}
	c.svc.Web = fake
	c.svc.Vault = sourceVault{}
	id := c.addSourceCredential("firecrawl", c.Account, "all_team_members", `{"base_url":"https://api.test"}`, true)
	req := object{"provider": "firecrawl", "url": sourceURL, "options": object{"limit": 1}}
	status := "website/crawl/status/job-a?provider=firecrawl"
	if v := c.JSON("GET", status, nil, 500); v["code"] != "crawl_failed" || fake.calls.Load() != 0 {
		t.Fatal(v)
	}
	if v := c.JSON("POST", "website/crawl", req, 200); v["job_id"] != "job-a" {
		t.Fatal(v)
	}
	web, err := c.svc.WebAccess(ctx, domain.Scope{Tenant: c.Tenant}, "firecrawl")
	if err != nil {
		t.Fatal(err)
	}
	r, _ := web.Reference(c.Tenant, "job-a")
	key := r.StorageKey() + ".receipt.json"
	b, err := c.svc.Files.Objects.Read(ctx, key, 4096)
	var receipt domain.Receipt
	if err != nil || json.Unmarshal(b, &receipt) != nil || receipt.Ref != r || receipt.Created.IsZero() {
		t.Fatal(string(b), err)
	}
	result := c.JSON("GET", status, nil, 200)
	if result["status"] != "completed" || result["time_consuming"] == nil || result["data"].([]any)[0].(object)["source_url"] != sourceURL {
		t.Fatal(result)
	}
	if err := c.svc.Files.Objects.Remove(ctx, key); err != nil {
		t.Fatal(err)
	}
	if err = c.Storage.Redis.Del(ctx, r.TimerKey()).Err(); err != nil {
		t.Fatal(err)
	}
	result = c.JSON("POST", "datasets/init", object{"indexing_technique": "economy", "data_source": websiteSource("firecrawl", "job-a", sourceURL, sourceURL+strings.Repeat("字", 260))}, 200)
	docs := result["documents"].([]any)
	info := docs[0].(object)["data_source_info"].(object)
	if info["provider_instance_id"] != web.Instance || info["mode"] != "crawl" || info["only_main_content"] != true || len([]rune(docs[1].(object)["name"].(string))) != 203 {
		t.Fatal(result)
	}
	cached, err := c.svc.WebsitePage(ctx, c.Tenant, info)
	if err != nil || *cached.Markdown != "旧资料" || fake.calls.Load() != 1 {
		t.Fatal(cached, err)
	}
	info["mode"] = "scrape"
	fresh, err := c.svc.WebsitePage(ctx, c.Tenant, info)
	if err != nil || *fresh.Markdown != "正文" {
		t.Fatal(fresh, err)
	}
	info["mode"] = "crawl"
	if _, err = c.svc.CrawlProgress(ctx, domain.Scope{Tenant: uuid.NewString()}, "firecrawl", "job-a"); err == nil || fake.calls.Load() != 1 {
		t.Fatal(err)
	}
	pgtest.Exec(t, c.Storage.PG, `UPDATE datasource_providers SET encrypted_credentials='{"base_url":"https://changed.test"}' WHERE id=$1`, id)
	if _, err = c.svc.WebsitePage(ctx, c.Tenant, info); err == nil {
		t.Fatal("changed endpoint accepted")
	}
	c.JSON("GET", status, nil, 500)
	pgtest.Exec(t, c.Storage.PG, `UPDATE datasource_providers SET encrypted_credentials='{"firecrawl_api_key":"new"}' WHERE id=$1`, id)
	c.JSON("GET", "website/crawl/status/remote?provider=firecrawl", nil, 200)
	if fake.calls.Load() != 2 {
		t.Fatal("remote claim made duplicate call")
	}
	if v := c.JSON("GET", "website/crawl/status/missing?provider=firecrawl", nil, 500); strings.Contains(domain.Text(v["message"]), "private") {
		t.Fatal(v)
	}
}

func TestJinaJobNeedsLocalProof(t *testing.T) {
	c := setup(t)
	f := &crawlFixture{}
	c.svc.Web = f
	c.svc.Vault = sourceVault{}
	c.addSourceCredential("jinareader", "", "all_team_members", `{"api_key":"token"}`, true)
	ctx := t.Context()
	status := "website/crawl/status/job-a?provider=jinareader"
	c.JSON("GET", status, nil, 500)
	body := object{"indexing_technique": "economy", "data_source": websiteSource("jinareader", "job-a", sourceURL)}
	c.JSON("POST", "datasets/init", body, 400)
	if f.calls.Load() != 0 {
		t.Fatal("used public Jina result as ownership proof")
	}
	w, _ := c.svc.WebAccess(ctx, domain.Scope{Tenant: c.Tenant}, "jinareader")
	ref, _ := w.Reference(c.Tenant, "job-a")
	key := ref.StorageKey() + ".receipt.json"
	c.svc.Store.MarkCrawl(ctx, ref, time.Now())
	c.JSON("GET", status, nil, 200)
	invalid := ref
	invalid.Tenant = uuid.NewString()
	b, _ := json.Marshal(domain.Receipt{Ref: invalid, Created: time.Now()})
	if err := c.svc.Files.Objects.Replace(ctx, key, b); err != nil {
		t.Fatal(err)
	}
	c.JSON("GET", status, nil, 500)
	c.JSON("POST", "datasets/init", body, 400)
	body["data_source"] = websiteSource("jinareader", "", sourceURL)
	v := c.JSON("POST", "datasets/init", body, 200)
	info := v["documents"].([]any)[0].(object)["data_source_info"].(object)
	if info["provider_instance_id"] != w.Instance {
		t.Fatal(info)
	}
	delete(info, "provider_instance_id")
	p, err := c.svc.WebsitePage(ctx, c.Tenant, info)
	if err != nil || *p.Markdown != "正文" {
		t.Fatal(p, err)
	}
	info["job_id"] = "job-a"
	if _, err = c.svc.WebsitePage(ctx, c.Tenant, info); err == nil {
		t.Fatal("missing instance accepted")
	}
}
