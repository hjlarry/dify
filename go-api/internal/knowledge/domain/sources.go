package domain

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
)

type SourceProvider struct {
	Name, Plugin, Secret string
	DefaultURL           string
}

func LookupSource(name string) (SourceProvider, error) {
	p := SourceProvider{Name: name}
	switch name {
	case "notion_datasource":
		p.Plugin, p.Secret = "langgenius/notion_datasource", "integration_secret"
	case "firecrawl":
		p.Plugin, p.Secret, p.DefaultURL = "langgenius/firecrawl_datasource", "firecrawl_api_key", "https://api.firecrawl.dev"
	case "watercrawl":
		p.Plugin, p.Secret, p.DefaultURL = "watercrawl/watercrawl_datasource", "api_key", "https://app.watercrawl.dev"
	case "jinareader":
		p.Plugin, p.Secret, p.DefaultURL = "langgenius/jina_datasource", "api_key", "https://adaptivecrawl-kir3wx7b3a-uc.a.run.app"
	default:
		return p, Invalid("Invalid data source provider.")
	}
	return p, nil
}

type SourceCredential struct {
	ID, Owner, AuthType, Name, Visibility string
	Sealed                                string `json:"-"`
	Avatar                                *string
	Default                               bool
	Updated                               time.Time
	Expires                               int64
}

var ErrSourceCredential = Invalid("Data source credential is unavailable.")
var ErrCrawlJob = Invalid("Crawl job not found")

func CrawlError(message string) error { return identity.Reject(500, "crawl_failed", message) }

type WebAccess struct {
	Provider, Base, Instance string
	Key                      string `json:"-"`
}

func (p SourceProvider) Website(credentials Object) (WebAccess, error) {
	a := WebAccess{Provider: p.Name}
	if p.DefaultURL == "" {
		return a, Invalid("Invalid website provider.")
	}
	for _, field := range []string{p.Secret, "base_url"} {
		if v, ok := credentials[field]; ok && v != nil {
			if _, ok := v.(string); !ok {
				return a, ErrSourceCredential
			}
		}
	}
	base := p.DefaultURL
	if custom := Text(credentials["base_url"]); custom != "" && p.Name != "jinareader" {
		base = strings.TrimSpace(custom)
	}
	u, err := (ExternalSettings{Endpoint: base}).URL()
	if err != nil {
		return a, Invalid("Invalid provider base URL")
	}
	host := strings.ToLower(u.Hostname())
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port := u.Port(); port != "" && ((u.Scheme != "http" || port != "80") && (u.Scheme != "https" || port != "443")) {
		host += ":" + port
	}
	a.Base = u.Scheme + "://" + host
	if p.Name != "watercrawl" {
		a.Base += strings.TrimRight(u.EscapedPath(), "/")
	}
	a.Instance = fmt.Sprintf("%x", sha256.Sum256([]byte(p.Name+"\x00"+a.Base)))
	a.Key = Text(credentials[p.Secret])
	return a, nil
}

func ValidPageURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Hostname() != "" && (u.Scheme == "http" || u.Scheme == "https") && u.User == nil
}

type CrawlRef struct {
	Tenant   string `json:"tenant_id"`
	Provider string `json:"provider"`
	Instance string `json:"provider_instance_id"`
	Job      string `json:"job_id"`
}
type Receipt struct {
	Created time.Time `json:"created_at"`
	Ref     CrawlRef  `json:"job_ref"`
}

var jobID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,255}$`)
var instanceID = regexp.MustCompile(`^[a-f0-9]{64}$`)

func (a WebAccess) Reference(tenant, job string) (CrawlRef, error) {
	p, err := LookupSource(a.Provider)
	if err != nil || p.DefaultURL == "" || !instanceID.MatchString(a.Instance) || uuid.Validate(tenant) != nil || (!jobID.MatchString(job) && (job != "" || a.Provider != "jinareader")) {
		return CrawlRef{}, ErrCrawlJob
	}
	return CrawlRef{Tenant: tenant, Provider: a.Provider, Instance: a.Instance, Job: job}, nil
}
func (r CrawlRef) StorageKey() string {
	return fmt.Sprintf("website_files/%s/%s/%s/%x", r.Tenant, r.Provider, r.Instance, sha256.Sum256([]byte(r.Job)))
}
func (r CrawlRef) TimerKey() string {
	return fmt.Sprintf("website_crawl:%s:%s:%s:%x", r.Tenant, r.Provider, r.Instance, sha256.Sum256([]byte(r.Job)))
}

type RefreshSourceFunc func(context.Context, SourceCredential) (string, int64, error)

func (r SourceCredential) NeedsRefresh() bool {
	return r.Expires != -1 && r.Expires < time.Now().Unix()+60
}

type SourceEdit struct {
	Stored     bool
	Action     string
	Credential SourceCredential
	Expected   *SourceCredential
}

var ErrSourceChanged = Invalid("Credential changed while it was being updated")
var ErrSourceName = Invalid("Authorization name is already exists")
var ErrSourceValidation = identity.Reject(400, "data_source_credential_validation_failed", "Failed to validate credentials. Check the credentials and try again.")
var ErrSourceThrottled = identity.Reject(429, "data_source_credential_validation_rate_limited", "The provider rate limited credential validation. Try again later.")
var ErrSourceUnavailable = identity.Reject(502, "data_source_credential_validation_unavailable", "Credential validation is temporarily unavailable. Try again later.")

type SourceClient struct {
	Sealed  string `json:"-"`
	System  string `json:"-"`
	Enabled bool
}

const SourceAuthorizationTTL = 5 * time.Minute

// SourceAuthorization preserves the 1.21.1 Redis representation, including
// in-flight consent requests across API restarts.
type SourceAuthorization struct {
	Flow       string `json:"oauth_flow,omitempty"`
	Builder    string `json:"subscription_builder_id,omitempty"`
	Tenant     string `json:"tenant_id"`
	Actor      string `json:"user_id"`
	Plugin     string `json:"plugin_id"`
	Provider   string `json:"provider"`
	Credential string `json:"credential_id,omitempty"`
	Visibility string `json:"visibility"`
	Identifier string `json:"plugin_unique_identifier"`
}

var ErrSourceOAuth = identity.Reject(502, "data_source_oauth_failed", "The data source could not complete authorization.")
var ErrSourceClient = identity.Reject(404, "not_found", "OAuth client is not configured for this data source.")
