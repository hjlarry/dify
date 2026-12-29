package app_test

import (
	"encoding/base64"
	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/platform/telemetry"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"strings"
	"testing"
)

func TestTraceConfigBridge(t *testing.T) {
	h := shareHost(t, `{"nodes":[]}`)
	db, ctx, vault := h.Storage.PG, t.Context(), h.w.Providers.Vault
	resolve := h.svc.TraceResolver(vault)
	scope := telemetry.Scope{Tenant: h.Tenant, App: h.app}
	off := func(scope telemetry.Scope) {
		t.Helper()
		d, err := resolve(ctx, scope)
		if err != nil || d.Endpoint != "" || len(d.Headers) > 0 {
			t.Fatal("unexpected active integration", err)
		}
	}
	put := func(name string, v provider.Credentials) {
		t.Helper()
		raw, err := vault.Encrypt(ctx, h.Tenant, v, domain.TraceSecrets(name))
		if err != nil || strings.Contains(raw, "private-") {
			t.Fatal("workspace encryption failed", err)
		}
		pgtest.Exec(t, db, `INSERT INTO trace_app_config(app_id,tracing_provider,tracing_config) VALUES($1,$2,$3) ON CONFLICT(app_id,tracing_provider) DO UPDATE SET tracing_config=excluded.tracing_config,is_active=true`, h.app, name, raw)
	}
	set := func(raw string) { t.Helper(); pgtest.Exec(t, db, "UPDATE apps SET tracing=$1 WHERE id=$2", raw, h.app) }
	put("langsmith", provider.Credentials{"api_key": "private-ls", "project": "Chat Demo", "endpoint": "https://example.org/gateway/otel/", "project_url": "https://ignore.invalid"})
	put("langfuse", provider.Credentials{"public_key": "public-lf", "secret_key": "private-lf", "host": "https://example.com/base/"})
	for _, p := range []string{"not-json", `{"enabled":false,"tracing_provider":"langsmith"}`, `{"enabled":true,"tracing_provider":"other"}`} {
		set(p)
		off(scope)
	}
	set(`{"enabled":true,"tracing_provider":"langsmith"}`)
	off(telemetry.Scope{Tenant: uuid.NewString(), App: h.app})
	off(telemetry.Scope{Tenant: h.Tenant, App: uuid.NewString()})
	dest, err := resolve(ctx, scope)
	if err != nil || dest.Updated.IsZero() || dest.Endpoint != "https://example.org/gateway/otel/v1/traces" || len(dest.Headers) != 2 || dest.Headers["x-api-key"] != "private-ls" || dest.Headers["Langsmith-Project"] != "Chat Demo" {
		t.Fatal("LangSmith bridge", err)
	}
	set(`{"enabled":true,"tracing_provider":"langfuse"}`)
	dest, err = resolve(ctx, scope)
	if err != nil || dest.Endpoint != "https://example.com/base/api/public/otel/v1/traces" || len(dest.Headers) != 1 || dest.Headers["Authorization"] != "Basic "+base64.StdEncoding.EncodeToString([]byte("public-lf:private-lf")) {
		t.Fatal("Langfuse bridge", err)
	}
	pgtest.Exec(t, db, "UPDATE trace_app_config SET is_active=false WHERE app_id=$1 AND tracing_provider='langfuse'", h.app)
	off(scope)
	for _, host := range []string{"https://name:pw@example.com", "ftp://example.com", "https://example.org?token=x"} {
		put("langfuse", provider.Credentials{"public_key": "key", "secret_key": "private-no", "host": host})
		if dest, err = resolve(ctx, scope); err == nil || strings.Contains(err.Error(), "private-") || dest.Endpoint != "" {
			t.Fatal("invalid host accepted or secret exposed")
		}
	}
	pgtest.Exec(t, db, `UPDATE trace_app_config SET tracing_config='{"public_key":"corrupt","secret_key":"broken"}' WHERE app_id=$1 AND tracing_provider='langfuse'`, h.app)
	if dest, err = resolve(ctx, scope); err == nil || dest.Endpoint != "" {
		t.Fatal("invalid credentials accepted")
	}
}
