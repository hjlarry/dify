package adapter

import (
	"context"
	_ "embed"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
)

// The portable chat and workflow templates from the 1.21.1 catalog.
// Retired modes and disabled feature configurations were removed.
//
//go:embed templates.json
var templates []byte

type templatePage struct {
	Items []struct {
		App                    domain.View
		ID                     string `json:"app_id"`
		Description, Copyright *string
		Privacy                *string `json:"privacy_policy"`
		Disclaimer             *string `json:"custom_disclaimer"`
		Categories             []string
		Position               *int
		Listed                 *bool `json:"is_listed"`
		Learn                  bool  `json:"is_learn_dify"`
	} `json:"recommended_apps"`
	Categories []string
}

type templateCatalog struct {
	pages        map[string]templatePage
	details      map[string]domain.View
	origin, base string
	client       *http.Client
	ttl          time.Duration
	mu           sync.Mutex
	cache        map[string]templateEntry
}

type templateEntry struct {
	body   []byte
	expiry time.Time
}

func NewTemplates(origin string) domain.Templates {
	var builtin struct {
		Pages   map[string]templatePage `json:"recommended_apps"`
		Details map[string]domain.View  `json:"app_details"`
	}
	if err := json.Unmarshal(templates, &builtin); err != nil {
		panic(err)
	}
	ttl, err := strconv.Atoi(os.Getenv("HOSTED_FETCH_APP_TEMPLATES_CACHE_TTL"))
	if err != nil || ttl < 0 {
		ttl = 600
	}
	c := &templateCatalog{pages: builtin.Pages, details: builtin.Details, origin: origin,
		ttl: time.Duration(ttl) * time.Second, cache: map[string]templateEntry{},
		client: &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}
	if mode := os.Getenv("HOSTED_FETCH_APP_TEMPLATES_MODE"); mode == "" || mode == "remote" {
		c.base = strings.TrimRight(os.Getenv("HOSTED_FETCH_APP_TEMPLATES_REMOTE_DOMAIN"), "/")
		if c.base == "" {
			c.base = "https://tmpl.dify.ai"
		}
	}
	return c
}

// The remote domain is deployment configuration. Request parameters are
// limited to supported locales and UUIDs. No user cookies or keys are sent.
func (c *templateCatalog) fetch(ctx context.Context, path string, dest any) int {
	if c.base == "" {
		return 0
	}
	c.mu.Lock()
	entry := c.cache[path]
	c.mu.Unlock()
	if time.Now().Before(entry.expiry) && json.Unmarshal(entry.body, dest) == nil {
		return http.StatusOK
	}
	req, err := http.NewRequestWithContext(ctx, "GET", c.base+"/apps"+path, nil)
	if err != nil {
		return 0
	}
	if c.origin != "" {
		req.Header.Set("Origin", c.origin)
	}
	res, err := c.client.Do(req)
	if err != nil {
		return 0
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != 200 {
		return res.StatusCode
	}
	const max = 8 << 20
	body, err := io.ReadAll(io.LimitReader(res.Body, max+1))
	if err != nil || len(body) > max || json.Unmarshal(body, dest) != nil {
		return 0
	}
	if c.ttl > 0 {
		c.mu.Lock()
		if len(c.cache) >= 64 {
			oldest := ""
			for k, v := range c.cache {
				if oldest == "" || v.expiry.Before(c.cache[oldest].expiry) {
					oldest = k
				}
			}
			delete(c.cache, oldest)
		}
		c.cache[path] = templateEntry{body: body, expiry: time.Now().Add(c.ttl)}
		c.mu.Unlock()
	}
	return 200
}

func templateMode(v any) bool {
	switch v {
	case "chat", "advanced-chat", "agent-chat", "agent", "workflow":
		return true
	}
	return false
}

func (p templatePage) entries(learnOnly bool) []domain.View {
	out := []domain.View{}
	for _, item := range p.Items {
		if learnOnly && !item.Learn || item.ID == "" {
			continue
		}
		var info domain.View
		if app := item.App; app != nil {
			if !templateMode(app["mode"]) {
				continue
			}
			info = domain.View{"id": app["id"], "name": app["name"], "mode": app["mode"], "icon": app["icon"], "icon_type": app["icon_type"], "icon_background": app["icon_background"], "icon_url": nil}
		}
		categories := item.Categories
		if categories == nil {
			categories = []string{}
		}
		out = append(out, domain.View{"app": info, "app_id": item.ID, "categories": categories, "description": item.Description,
			"copyright": item.Copyright, "privacy_policy": item.Privacy, "custom_disclaimer": item.Disclaimer, "position": item.Position, "is_listed": item.Listed, "can_trial": false})
	}
	return out
}

func (c *templateCatalog) Page(ctx context.Context, language string, learn bool) (domain.View, error) {
	lang, _ := identity.LanguageZone(language)
	path := "?language=" + url.QueryEscape(lang)
	if learn {
		path = "/learn-dify" + path
	}
	var page templatePage
	remote := c.fetch(ctx, path, &page) == 200
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if !remote {
		page = c.pages[lang]
	}
	items := page.entries(learn && !remote)
	if learn && !remote && len(items) == 0 && lang != "en-US" {
		items = c.pages["en-US"].entries(true)
	}
	out := domain.View{"recommended_apps": items}
	if !learn {
		if len(items) == 0 || page.Categories == nil {
			page.Categories = []string{}
		}
		out["categories"] = page.Categories
	}
	return out, nil
}

func (c *templateCatalog) Detail(ctx context.Context, id string) (domain.View, error) {
	parsed, err := uuid.Parse(id)
	if err != nil {
		return nil, domain.ErrTemplateMissing
	}
	id = parsed.String()
	var d domain.View
	switch c.fetch(ctx, "/"+id, &d) {
	case 0:
		d = c.details[id]
	case 200:
	default:
		return nil, domain.ErrTemplateMissing
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if d["id"] != id || !templateMode(d["mode"]) {
		return nil, domain.ErrTemplateMissing
	}
	data, ok := d["export_data"].(string)
	if !ok && (d["mode"] != "agent" || d["package_url"] == nil) {
		return nil, domain.ErrTemplateMissing
	}
	return domain.View{"id": id, "mode": d["mode"], "name": d["name"], "icon": d["icon"], "icon_background": d["icon_background"],
		"export_data": data, "package_url": d["package_url"], "version_id": d["version_id"], "can_trial": false}, nil
}
