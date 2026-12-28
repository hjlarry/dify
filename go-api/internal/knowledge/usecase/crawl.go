package usecase

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

const retainedPageLimit = 64 << 20

func (s *Service) readReceipt(ctx context.Context, r domain.CrawlRef) (bool, error) {
	raw, err := s.Files.Objects.Read(ctx, r.StorageKey()+".receipt.json", 4096)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var receipt domain.Receipt
	d := json.NewDecoder(strings.NewReader(string(raw)))
	d.DisallowUnknownFields()
	if !json.Valid(raw) || d.Decode(&receipt) != nil || receipt.Created.IsZero() || receipt.Ref != r {
		return false, domain.Invalid("Invalid crawl job receipt")
	}
	return true, nil
}
func (s *Service) saveReceipt(ctx context.Context, r domain.CrawlRef, now time.Time) error {
	data, err := json.Marshal(domain.Receipt{Ref: r, Created: now})
	if err != nil {
		return err
	}
	err = s.Files.Objects.Create(ctx, r.StorageKey()+".receipt.json", data)
	if errors.Is(err, fs.ErrExist) {
		if ok, err := s.readReceipt(ctx, r); err != nil || ok {
			return err
		}
		return domain.ErrCrawlJob
	}
	return err
}
func (s *Service) StartCrawl(ctx context.Context, a domain.Scope, c domain.CrawlCommand) (domain.CrawlStart, error) {
	out := domain.CrawlStart{}
	opts, err := c.Parse()
	if err != nil {
		return out, err
	}
	web, err := s.WebAccess(ctx, a, c.Provider)
	if err != nil {
		return out, err
	}
	out, err = s.Web.Start(ctx, web, c.URL, opts)
	if err != nil || out.Page != nil {
		return out, err
	}
	ref, err := web.Reference(a.Tenant, out.Job)
	if err != nil || ref.Job == "" {
		return out, domain.ErrCrawlJob
	}
	now := time.Now().UTC()
	if err = s.saveReceipt(ctx, ref, now); err != nil {
		return out, err
	}
	s.Store.MarkCrawl(ctx, ref, now)
	return out, nil
}

func (s *Service) cachedPages(ctx context.Context, r domain.CrawlRef) ([]domain.SourcePage, error) {
	if r.Provider != "firecrawl" {
		return nil, nil
	}
	b, err := s.Files.Objects.Read(ctx, r.StorageKey()+".json", retainedPageLimit)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var pages []domain.SourcePage
	if json.Unmarshal(b, &pages) != nil || pages == nil {
		return nil, domain.Invalid("Invalid crawl cache data")
	}
	return pages, nil
}

// Client-selected job IDs need an independent claim. The Jina job lookup
// is public, so a successful remote read would not establish ownership.
func (s *Service) claim(ctx context.Context, tenant string, web domain.WebAccess, job string) (domain.CrawlRef, *domain.CrawlProgress, error) {
	r, err := web.Reference(tenant, job)
	if err != nil || job == "" {
		return r, nil, err
	}
	if ok, err := s.readReceipt(ctx, r); err != nil || ok {
		return r, nil, err
	}
	var progress *domain.CrawlProgress
	if started := s.Store.CrawlStarted(ctx, r); !(started > 0 && !math.IsInf(started, 0)) {
		pages, err := s.cachedPages(ctx, r)
		if err != nil {
			return r, nil, err
		}
		if pages == nil {
			if r.Provider == "jinareader" || strings.TrimSpace(web.Key) == "" {
				return r, nil, domain.ErrCrawlJob
			}
			result, err := s.Web.Progress(ctx, web, job)
			if err != nil {
				return r, nil, err
			}
			if result.Job != job {
				return r, nil, domain.ErrCrawlJob
			}
			progress = &result
		}
	}
	return r, progress, s.saveReceipt(ctx, r, time.Now().UTC())
}

func (s *Service) crawlProgress(ctx context.Context, web domain.WebAccess, r domain.CrawlRef, known *domain.CrawlProgress) (domain.CrawlProgress, error) {
	var p domain.CrawlProgress
	var err error
	if known != nil {
		p = *known
	} else {
		p, err = s.Web.Progress(ctx, web, r.Job)
	}
	if err != nil {
		return p, err
	}
	if p.Job != r.Job {
		return p, domain.ErrCrawlJob
	}
	if p.Pages == nil {
		p.Pages = []domain.SourcePage{}
	}
	if r.Provider == "firecrawl" && p.Status == "completed" {
		if len(p.Pages) > 0 {
			payload, err := json.Marshal(p.Pages)
			if err != nil || len(payload) > retainedPageLimit {
				return p, domain.Invalid("Crawl result is too large.")
			}
			if err = s.Files.Objects.Replace(ctx, r.StorageKey()+".json", payload); err != nil {
				return p, err
			}
		}
		if start := s.Store.CrawlStarted(ctx, r); start > 0 {
			p.Time = fmt.Sprintf("%.2f", math.Abs(float64(time.Now().UnixMicro())/1e6-start))
		}
	}
	return p, nil
}
func (s *Service) CrawlProgress(ctx context.Context, a domain.Scope, provider, job string) (domain.CrawlProgress, error) {
	var result domain.CrawlProgress
	web, err := s.WebAccess(ctx, a, provider)
	if err != nil {
		return result, err
	}
	ref, known, err := s.claim(ctx, a.Tenant, web, job)
	if err != nil {
		return result, err
	}
	if ref.Job == "" {
		return result, domain.ErrCrawlJob
	}
	return s.crawlProgress(ctx, web, ref, known)
}
func (s *Service) authorizeSources(ctx context.Context, a domain.Scope, sources []domain.DocumentSource) error {
	if len(sources) == 0 {
		return nil
	}
	switch sources[0].Type {
	case "notion_import":
		seen := map[string]bool{}
		for _, src := range sources {
			id := domain.Text(src.Info["credential_id"])
			if !seen[id] {
				if _, err := s.notionCredentials(ctx, a, id, false); err != nil {
					return err
				}
				seen[id] = true
			}
		}
	case "website_crawl":
		info := sources[0].Info
		web, err := s.WebAccess(ctx, a, domain.Text(info["provider"]))
		if err != nil {
			return err
		}
		r, _, err := s.claim(ctx, a.Tenant, web, domain.Text(info["job_id"]))
		if err != nil {
			return err
		}
		for _, source := range sources {
			if source.Info["provider"] != r.Provider || source.Info["job_id"] != r.Job {
				return domain.ErrCrawlJob
			}
			source.Info["provider_instance_id"] = r.Instance
		}
	}
	return nil
}

func (s *Service) storedWebsite(ctx context.Context, tenant string, info domain.Object) (domain.WebAccess, domain.CrawlRef, error) {
	web, err := s.WebAccess(ctx, domain.Scope{Tenant: tenant}, domain.Text(info["provider"]))
	if err != nil {
		return web, domain.CrawlRef{}, err
	}
	job, ok := info["job_id"].(string)
	if !ok {
		return web, domain.CrawlRef{}, domain.ErrCrawlJob
	}
	r, err := web.Reference(tenant, job)
	if err != nil {
		return web, r, err
	}
	if !(r.Provider == "jinareader" && job == "" && info["provider_instance_id"] == nil) && info["provider_instance_id"] != r.Instance {
		return web, r, domain.Invalid("Website provider endpoint has changed")
	}
	if !domain.ValidPageURL(domain.Text(info["url"])) {
		return web, r, domain.Invalid("Invalid website URL.")
	}
	return web, r, nil
}

// WebsitePage reads only persisted or just-authorized document metadata.
func (s *Service) WebsitePage(ctx context.Context, tenant string, info domain.Object) (domain.SourcePage, error) {
	var page domain.SourcePage
	web, r, err := s.storedWebsite(ctx, tenant, info)
	if err != nil {
		return page, err
	}
	target := domain.Text(info["url"])
	if info["mode"] == "scrape" || r.Job == "" {
		return s.Web.Scrape(ctx, web, target, info["only_main_content"] != false)
	}
	pages, err := s.cachedPages(ctx, r)
	if err != nil {
		return page, err
	}
	if pages == nil {
		progress, err := s.crawlProgress(ctx, web, r, nil)
		if err != nil {
			return page, err
		}
		if progress.Status != "completed" {
			return page, domain.Invalid("Crawl job is not completed")
		}
		pages = progress.Pages
	}
	for _, p := range pages {
		if p.URL != nil && *p.URL == target {
			return p, nil
		}
	}
	return page, domain.Invalid("Page not found in crawl results.")
}
