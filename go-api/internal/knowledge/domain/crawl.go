package domain

import (
	"context"
	"strings"
)

type CrawlCommand struct {
	Provider string `json:"provider"`
	URL      string `json:"url"`
	Options  Object `json:"options"`
}
type CrawlOptions struct {
	Sub, Main                        bool
	Includes, Excludes               []string
	Limit, Depth, Prompt, UseSitemap any
}

func (c CrawlCommand) Parse() (CrawlOptions, error) {
	o := CrawlOptions{Includes: []string{}, Excludes: []string{}, Sub: c.Options["crawl_sub_pages"] == true, Main: c.Options["only_main_content"] == true, Limit: 1, Depth: 1, Prompt: c.Options["prompt"], UseSitemap: true}
	if !ValidPageURL(c.URL) {
		return o, Invalid("URL is required")
	}
	if len(c.Options) == 0 {
		return o, Invalid("Options are required")
	}
	if !o.Sub {
		return o, nil
	}
	if v, ok := c.Options["limit"]; ok {
		o.Limit = v
	}
	if v, ok := c.Options["use_sitemap"]; ok {
		o.UseSitemap = v
	}
	o.Depth = c.Options["max_depth"]
	if c.Provider != "jinareader" {
		for k, out := range map[string]*[]string{"includes": &o.Includes, "excludes": &o.Excludes} {
			if v := c.Options[k]; v != nil && v != "" {
				s, ok := v.(string)
				if !ok {
					return o, Invalid(k + " must be a comma-separated string")
				}
				*out = strings.Split(s, ",")
			}
		}
	}
	return o, nil
}

type SourcePage struct {
	Title       *string `json:"title"`
	Description *string `json:"description"`
	URL         *string `json:"source_url"`
	Markdown    *string `json:"markdown"`
}
type CrawlStart struct {
	Status string `json:"status"`
	Job    string `json:"job_id,omitempty"`
	Page   Object `json:"data,omitempty"`
}
type CrawlProgress struct {
	Job     string       `json:"job_id"`
	Status  string       `json:"status"`
	Total   int          `json:"total"`
	Current int          `json:"current"`
	Pages   []SourcePage `json:"data"`
	Time    any          `json:"time_consuming,omitempty"`
}
type WebGateway interface {
	Start(context.Context, WebAccess, string, CrawlOptions) (CrawlStart, error)
	Progress(context.Context, WebAccess, string) (CrawlProgress, error)
	Scrape(context.Context, WebAccess, string, bool) (SourcePage, error)
}

func ValidCrawlID(s string) bool { return jobID.MatchString(s) }
