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
	return telemetry.Destination{Provider: name, Endpoint: u.String(), Headers: headers}, nil
}

type TraceVerifier interface {
	Verify(context.Context, string, provider.Credentials) (provider.Credentials, error)
}

func (s *Service) traceCredentials(ctx context.Context, sc domain.Scope, r *domain.TraceConfig) (provider.Credentials, error) {
	if s.Vault == nil || r == nil || r.Encrypted == "" {
		return nil, domain.ErrTraceProcessing
	}
	values, err := s.Vault.Decrypt(ctx, sc.Tenant, r.Encrypted, domain.TraceSecrets(r.Provider))
	if err != nil {
		return nil, domain.ErrTraceProcessing
	}
	normalized, err := domain.TraceSubmission(r.Provider, values, nil)
	if err != nil {
		return nil, domain.ErrTraceProcessing
	}
	return normalized, nil
}

func (s *Service) SaveTraceConfig(ctx context.Context, sc domain.Scope, form domain.TraceForm, patch bool) error {
	current, err := s.Apps.TraceConfig(ctx, sc, form.Provider)
	if err != nil {
		return err
	}
	if !patch && current != nil {
		return domain.ErrTraceExists
	}
	if patch && current == nil {
		return domain.ErrTraceMissing
	}
	encrypted, err := s.prepareTraceConfig(ctx, sc, form.Provider, form.Config, current)
	if err != nil {
		return err
	}
	return s.Apps.SaveTraceConfig(ctx, sc, form.Provider, encrypted, current, form.Activate)
}

func (s *Service) prepareTraceConfig(ctx context.Context, sc domain.Scope, name string, values provider.Credentials, current *domain.TraceConfig) (string, error) {
	var old provider.Credentials
	if current != nil {
		// A complete replacement can repair a saved configuration with unreadable
		// ciphertext. No value from that revision may be reused in that case.
		old, _ = s.traceCredentials(ctx, sc, current)
	}
	cfg, err := domain.TraceSubmission(name, values, old)
	if err != nil {
		return "", err
	}
	if s.TraceVerifier == nil || s.Vault == nil {
		return "", domain.ErrTraceProcessing
	}
	verified, err := s.TraceVerifier.Verify(ctx, name, cfg)
	if err != nil {
		return "", domain.ErrTraceVerify
	}
	encrypted, err := s.Vault.Encrypt(ctx, sc.Tenant, verified, domain.TraceSecrets(name))
	if err != nil {
		return "", domain.ErrTraceProcessing
	}
	return encrypted, nil
}

func (s *Service) SetTracePolicy(ctx context.Context, sc domain.Scope, p domain.TracePolicy) error {
	var current *domain.TraceConfig
	if p.Enabled {
		if p.Provider == nil {
			return domain.ErrTraceMissing
		}
		r, err := s.Apps.TraceConfig(ctx, sc, *p.Provider)
		if err != nil {
			return err
		}
		if r == nil || !r.Active || r.Encrypted == "" {
			return domain.ErrTraceMissing
		}
		if _, err = s.traceCredentials(ctx, sc, r); err != nil {
			return err
		}
		current = r
	}
	return s.Apps.SetTracePolicy(ctx, sc, p, current)
}

func (s *Service) RetryTrace(ctx context.Context, sc domain.Scope, source domain.TraceSource, ack bool) (domain.TraceRunStatus, error) {
	status, err := s.Apps.TraceRun(ctx, sc, source)
	if err != nil {
		return domain.TraceRunStatus{}, err
	}
	ref := domain.TraceRunRef{Tenant: sc.Tenant, App: sc.App, ID: status.RunID}
	if err = s.Apps.ReleaseTrace(ctx, ref, ack); err != nil {
		return domain.TraceRunStatus{}, err
	}
	return s.Apps.TraceRun(ctx, sc, source)
}
