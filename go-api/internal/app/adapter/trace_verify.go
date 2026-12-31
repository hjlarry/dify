package adapter

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/outbound"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

// TraceVerifier performs the Console connection check only. Span delivery uses
// OTLP. Credentials and response bodies must never be included in errors.
type TraceVerifier struct{ client *http.Client }

func NewTraceVerifier() *TraceVerifier {
	client := outbound.NewClient(10 * time.Second)
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &TraceVerifier{client: client}
}

func (v *TraceVerifier) get(ctx context.Context, target string, headers http.Header, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return domain.ErrTraceVerify
	}
	req.Header = headers.Clone()
	req.Header.Set("Accept", "application/json")
	resp, err := v.client.Do(req)
	if err != nil {
		return domain.ErrTraceVerify
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return domain.ErrTraceVerify
	}
	const limit = 8 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(body) > limit || json.Unmarshal(body, out) != nil {
		return domain.ErrTraceVerify
	}
	return nil
}

func (v *TraceVerifier) Verify(ctx context.Context, name string, input provider.Credentials) (provider.Credentials, error) {
	cfg := maps.Clone(input)
	field := func(key string) string { s, _ := cfg[key].(string); return s }
	switch name {
	case "langfuse":
		req := http.Request{Header: http.Header{}}
		req.SetBasicAuth(field("public_key"), field("secret_key"))
		var response struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		if err := v.get(ctx, field("host")+"/api/public/projects", req.Header, &response); err != nil {
			return nil, err
		}
		if len(response.Data) == 0 || response.Data[0].ID == "" {
			return nil, domain.ErrTraceVerify
		}
		cfg["project_key"] = response.Data[0].ID
		cfg["project_url"] = nil
	case "langsmith":
		endpoint := field("endpoint")
		headers := http.Header{"X-Api-Key": {field("api_key")}}
		first := func(q url.Values, key string) (string, error) {
			var sessions []json.RawMessage
			if err := v.get(ctx, endpoint+"/sessions?"+q.Encode(), headers, &sessions); err != nil || sessions == nil {
				return "", domain.ErrTraceVerify
			}
			if len(sessions) == 0 {
				return "", nil
			}
			var session map[string]any
			if json.Unmarshal(sessions[0], &session) != nil {
				return "", domain.ErrTraceVerify
			}
			raw, _ := session[key].(string)
			id, err := uuid.Parse(raw)
			if err != nil {
				return "", domain.ErrTraceVerify
			}
			return id.String(), nil
		}
		tenant, err := first(url.Values{"limit": {"1"}}, "tenant_id")
		if err != nil {
			return nil, err
		}
		project, err := first(url.Values{"limit": {"1"}, "name": {field("project")}, "include_stats": {"false"}}, "id")
		if err != nil {
			return nil, err
		}
		web, err := langsmithWeb(endpoint)
		if err != nil {
			return nil, err
		}
		if tenant != "" {
			web += "/o/" + tenant + "/projects"
			if project != "" {
				web += "/p/" + project
			}
		}
		cfg["project_url"] = web
	default:
		return nil, domain.ErrTraceProvider
	}
	return cfg, nil
}

func langsmithWeb(endpoint string) (string, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Hostname() == "" {
		return "", domain.ErrTraceInvalid
	}
	for _, suffix := range []string{"/api", "/api/v1"} {
		if strings.HasSuffix(u.Path, suffix) {
			return strings.TrimSuffix(endpoint, suffix), nil
		}
	}
	for _, region := range []string{"eu.", "aws.", "apac.", "dev.", "beta."} {
		if strings.HasPrefix(strings.ToLower(u.Hostname()), region) {
			return "https://" + region + "smith.langchain.com", nil
		}
	}
	return "https://smith.langchain.com", nil
}
