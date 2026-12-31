package usecase

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
)

func optionalText(v any) *string {
	if text, ok := v.(string); ok {
		return &text
	}
	return nil
}

func validRetrievalProfile(v domain.Object) bool {
	rerank, _ := v["rerank"].(domain.Object)
	threshold, _ := v["score_threshold"].(domain.Object)
	return rerank["enabled"] == true && rerank["model"] != nil && (threshold["enabled"] != true || threshold["value"] != nil)
}

func ParseSpaceCreation(body domain.Object) (domain.SpaceCreation, error) {
	var c domain.SpaceCreation
	data, err := productResponse("KnowledgeFSSpaceCreatePayload", body)
	if err != nil {
		return c, domain.ErrProductRequest
	}
	c.Visibility, _ = data["visibility"].(string)
	seen := map[string]bool{}
	for _, item := range data["members"].([]any) {
		id := item.(domain.Object)["account_id"].(string)
		if seen[id] {
			return c, domain.ErrProductRequest
		}
		seen[id] = true
		c.Members = append(c.Members, id)
	}
	if (c.Visibility == "partial_members") != (len(c.Members) > 0) {
		return c, domain.ErrProductRequest
	}
	r := &c.Request
	r.Name = data["name"].(string)
	r.Slug = data["slug"].(string)
	r.Icon = optionalText(data["icon"])
	r.Description = optionalText(data["description"])
	r.IdempotencyKey, _ = data["idempotency_key"].(string)
	if model := data["embedding"]; model != nil {
		r.Model = serializeModel(productModels["KnowledgeFSModelIntent"], model).(domain.Object)
	}
	if profile, ok := data["retrieval"].(domain.Object); ok {
		if r.Model == nil || !validRetrievalProfile(profile) {
			return c, domain.ErrProductRequest
		}
		r.Profile = serializeModel(productModels["KnowledgeFSRetrievalProfileIntent"], profile).(domain.Object)
	}
	source, _ := data["initial_source"].(domain.Object)
	if source != nil {
		if err := validateInitialSource(source); err != nil {
			return c, err
		}
	}
	c.Initial = source
	return c, nil
}

func sourceFingerprint(v domain.Object) (string, error) {
	raw, err := pyjson.CompactSorted(domain.Object{"credentialId": v["credential_id"], "datasource": v["datasource"], "parameters": v["parameters"], "pluginId": v["plugin_id"], "provider": v["provider"]})
	if err != nil {
		return "", domain.ErrProductRequest
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(raw))), nil
}

func validateInitialSource(v domain.Object) error {
	if (v["sync_policy"] == "custom") != (v["custom_interval_seconds"] != nil) {
		return domain.ErrProductRequest
	}
	// Pydantic excludes null DTO fields, but preserves nulls in the plugin's
	// arbitrary parameters dictionary.
	dropNulls := func(m domain.Object) {
		for k, val := range m {
			if val == nil {
				delete(m, k)
			}
		}
	}
	dropNulls(v)
	items := v["selection"].([]any)
	website := v["kind"] == "website_crawl"
	if website {
		limit, err := strconv.ParseFloat(fmt.Sprint(v["crawl_options"].(domain.Object)["limit"]), 64)
		if err != nil || limit < float64(len(items)) {
			return domain.ErrProductRequest
		}
		if expected, ok := v["preview_configuration_fingerprint"]; ok {
			if fp, err := sourceFingerprint(v); err != nil || expected != fp {
				return domain.ErrProductRequest
			}
		}
	}
	for _, item := range items {
		row := item.(domain.Object)
		dropNulls(row)
		if !website {
			continue
		}
		raw := strings.TrimSpace(row["source_url"].(string))
		row["source_url"] = raw
		if canonical, ok := row["canonical_url"].(string); ok {
			raw = canonical
		}
		row["canonical_url"] = canonicalSourceURL(raw)
	}
	return nil
}

// A comparison key for website selection, never a server-side fetch URL.
func canonicalSourceURL(raw string) string {
	value := strings.TrimSpace(raw)
	u, err := url.Parse(value)
	if err != nil || u.Hostname() == "" || u.Scheme != "http" && u.Scheme != "https" {
		return value
	}
	host := strings.ToLower(u.Hostname())
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if rawPort := u.Port(); rawPort != "" {
		port, err := strconv.ParseUint(rawPort, 10, 16)
		if err != nil {
			return value
		}
		if (u.Scheme != "http" || port != 80) && (u.Scheme != "https" || port != 443) {
			host += ":" + strconv.FormatUint(port, 10)
		}
	}
	// Preserve the input's percent escapes and unescaped Unicode.
	_, tail, _ := strings.Cut(value, "://")
	tail, _, _ = strings.Cut(tail, "#")
	tail, _, _ = strings.Cut(tail, "?")
	_, path, _ := strings.Cut(tail, "/")
	path = "/" + path
	if path != "/" {
		path = strings.TrimRight(path, "/")
	}
	if u.RawQuery != "" {
		path += "?" + u.RawQuery
	}
	return u.Scheme + "://" + host + path
}

func (s *Service) CreateProductSpace(ctx context.Context, actor domain.Scope, body domain.Object) (domain.SpaceCreated, error) {
	var empty domain.SpaceCreated
	c, err := ParseSpaceCreation(body)
	if err != nil {
		return empty, err
	}
	if err = s.SpaceGate.Require(ctx, actor.Tenant); err != nil {
		return empty, err
	}
	if actor.RBAC {
		scenes := []string{"dataset_create_and_management"}
		if c.Visibility != "only_me" {
			scenes = append(scenes, "dataset_access_config")
		}
		for _, scene := range scenes {
			allowed, err := s.Auth.Enterprise.CheckAccess(ctx, actor.Tenant, actor.Account, scene, "dataset", "")
			if err != nil || !allowed {
				return empty, domain.ErrProductAccess
			}
		}
	}
	return s.Store.CreateSpace(ctx, actor, c)
}
