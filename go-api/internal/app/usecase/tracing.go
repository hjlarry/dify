package usecase

import (
	"context"
	"encoding/base64"
	"errors"
	"net/url"
	"strings"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/telemetry"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

var errTraceConfig = errors.New("unavailable trace destination")

func (s *Service) TraceResolver(vault provider.Vault) telemetry.Resolve {
	return func(ctx context.Context, scope telemetry.Scope) (telemetry.Destination, error) {
		cfg, err := s.Apps.TraceDestination(ctx, scope.Tenant, scope.App)
		if err != nil || cfg.Provider == "" {
			return telemetry.Destination{}, err
		}
		secrets := domain.TraceSecrets(cfg.Provider)
		if len(secrets) == 0 || vault == nil {
			return telemetry.Destination{}, errTraceConfig
		}
		values, err := vault.Decrypt(ctx, scope.Tenant, cfg.Config, secrets)
		if err != nil {
			return telemetry.Destination{}, errTraceConfig
		}
		dest, err := traceEndpoint(cfg.Provider, values)
		dest.Updated = cfg.Updated
		return dest, err
	}
}

// Translate existing 1.21.1 workspace credentials to OTLP/HTTP, never
// forwarding unrelated provider options or derived Console project URLs.
func traceEndpoint(name string, values provider.Credentials) (telemetry.Destination, error) {
	get := func(key string) string { v, _ := values[key].(string); return strings.TrimSpace(v) }
	var host, prefix string
	headers := map[string]string{}
	switch name {
	case "langsmith":
		key, project := get("api_key"), get("project")
		if key == "" || project == "" {
			return telemetry.Destination{}, errTraceConfig
		}
		headers["x-api-key"], headers["Langsmith-Project"] = key, project
		host, prefix = get("endpoint"), "/otel"
		if host == "" {
			host = "https://api.smith.langchain.com"
		}
	case "langfuse":
		public, secret := get("public_key"), get("secret_key")
		if public == "" || secret == "" || strings.Contains(public, ":") {
			return telemetry.Destination{}, errTraceConfig
		}
		headers["Authorization"] = "Basic " + base64.StdEncoding.EncodeToString([]byte(public+":"+secret))
		host, prefix = get("host"), "/api/public/otel"
		if host == "" {
			host = "https://api.langfuse.com"
		}
	default:
		return telemetry.Destination{}, errTraceConfig
	}
	for _, v := range headers {
		if strings.ContainsAny(v, "\r\n\x00") {
			return telemetry.Destination{}, errTraceConfig
		}
	}
	u, err := url.Parse(host)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Scheme != "https" && !(name == "langfuse" && u.Scheme == "http") {
		return telemetry.Destination{}, errTraceConfig
	}
	u.Path = strings.TrimRight(u.Path, "/")
	if !strings.HasSuffix(u.Path, "/v1/traces") {
		if !strings.HasSuffix(u.Path, prefix) {
			u.Path += prefix
		}
		u.Path += "/v1/traces"
	}
	return telemetry.Destination{Endpoint: u.String(), Headers: headers}, nil
}
