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
	cfg, err := domain.TraceSubmission(name, values, nil)
	if err != nil {
		return telemetry.Destination{}, errTraceConfig
	}
	get := func(key string) string { v, _ := cfg[key].(string); return v }
	var host, prefix string
	headers := map[string]string{}
	switch name {
	case "langsmith":
		headers["x-api-key"], headers["Langsmith-Project"] = get("api_key"), get("project")
		host, prefix = get("endpoint"), "/otel"
	case "langfuse":
		headers["Authorization"] = "Basic " + base64.StdEncoding.EncodeToString([]byte(get("public_key")+":"+get("secret_key")))
		host, prefix = get("host"), "/api/public/otel"
	default:
		return telemetry.Destination{}, errTraceConfig
	}
	u, err := url.Parse(host)
	if err != nil {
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
