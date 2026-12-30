package app_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/platform/telemetry"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

type projectVerifier struct{ calls atomic.Int32 }

func (v *projectVerifier) Verify(ctx context.Context, name string, values provider.Credentials) (provider.Credentials, error) {
	v.calls.Add(1)
	if name == "langsmith" {
		if values["api_key"] != "private-fixture-key" {
			return nil, errors.New("private rejection body")
		}
		values["project_url"] = "https://smith.langchain.com/o/workspace/projects"
	} else {
		values["project_key"] = "lf-project"
	}
	return values, nil
}

func TestTraceConsoleLifecycle(t *testing.T) {
	type obj = map[string]any
	h := shareHost(t, `{"nodes":[]}`)
	v := &projectVerifier{}
	h.svc.TraceVerifier = v
	scope := telemetry.Scope{Tenant: h.Tenant, App: h.app}
	resolve := h.svc.TraceResolver(h.w.Providers.Vault)
	root := "apps/" + h.app + "/trace"
	cfg := root + "-config"
	read := cfg + "?tracing_provider=langsmith"
	form := obj{"api_key": "private-fixture-key", "project": "First", "project_url": "https://forged.example", "ignored": "private-other"}
	save := obj{"tracing_provider": "langsmith", "tracing_config": form, "activate": true}
	if h.JSON("GET", read, nil, 200)["has_not_configured"] != true {
		t.Fatal("configuration already present")
	}
	h.JSON("POST", root, obj{}, 422)
	h.JSON("POST", root, obj{"enabled": true}, 422)
	h.JSON("POST", root, obj{"enabled": true, "tracing_provider": "langsmith"}, 404)
	h.JSON("POST", root, obj{"enabled": false, "tracing_provider": "unsupported"}, 400)
	h.JSON("POST", cfg, obj{"tracing_provider": "langsmith", "tracing_config": obj{"project": 5}}, 422)
	h.JSON("PATCH", cfg, save, 404)
	h.JSON("POST", root, obj{"enabled": false, "capture_content": true, "capture_agent": false}, 200)
	h.JSON("POST", cfg, save, 201)
	h.JSON("POST", cfg, save, 409)
	p := h.JSON("GET", root, nil, 200)
	if p["enabled"] != true || p["tracing_provider"] != "langsmith" || p["capture_content"] != true || p["capture_agent"] != false {
		t.Fatal(p)
	}
	record := h.JSON("GET", read, nil, 200)
	fields := record["tracing_config"].(obj)
	raw, _ := json.Marshal(record)
	if strings.Contains(string(raw), "private") || len(fields) != 3 || fields["project_url"] != "https://smith.langchain.com/o/workspace/projects" || record["app_id"] != h.app || record["configured_secrets"].([]any)[0] != "api_key" || fields["api_key"] != nil {
		t.Fatal("unexpected tracing fields or leaked credentials")
	}
	var persisted string
	if err := h.Storage.PG.QueryRow(t.Context(), "SELECT tracing_config::text FROM trace_app_config WHERE app_id=$1", h.app).Scan(&persisted); err != nil || strings.Contains(persisted, "private") || strings.Contains(persisted, "forged") {
		t.Fatal("config not sealed", err)
	}
	dest, err := resolve(t.Context(), scope)
	if err != nil || dest.Headers["x-api-key"] != "private-fixture-key" || dest.Headers["Langsmith-Project"] != "First" {
		t.Fatal("could not resolve verified config", err)
	}
	replacement := obj{"tracing_provider": "langsmith", "tracing_config": obj{"project": "Next", "endpoint": "https://new.example.test"}}
	if r := h.JSON("PATCH", cfg, replacement, 400); r["code"] != "invalid_tracing_config" || v.calls.Load() != 1 {
		t.Fatal("redirected credential")
	}
	replacement["tracing_config"] = obj{"project": "Next", "api_key": "wrong-secret"}
	if r := h.JSON("PATCH", cfg, replacement, 400); r["code"] != "tracing_config_verification_failed" || strings.Contains(r["message"].(string), "private") {
		t.Fatal("verification error")
	}
	if h.JSON("GET", read, nil, 200)["tracing_config"].(obj)["project"] != "First" {
		t.Fatal("invalid edit committed")
	}
	replacement["tracing_config"] = obj{"project": "Next", "api_key": ""}
	h.JSON("PATCH", cfg, replacement, 200)
	dest, err = resolve(t.Context(), scope)
	if err != nil || dest.Headers["Langsmith-Project"] != "Next" || dest.Headers["x-api-key"] != "private-fixture-key" {
		t.Fatal("patch lost credential", err)
	}
	pgtest.Exec(t, h.Storage.PG, `UPDATE trace_app_config SET tracing_config='{"api_key":"broken","project":"Next"}' WHERE app_id=$1`, h.app)
	h.JSON("POST", root, obj{"enabled": true, "tracing_provider": "langsmith"}, 500)
	h.JSON("PATCH", cfg, replacement, 400)
	h.JSON("PATCH", cfg, save, 200)
	h.JSON("DELETE", read, nil, 204)
	h.JSON("DELETE", read, nil, 404)
	p = h.JSON("GET", root, nil, 200)
	if p["enabled"] != false || p["tracing_provider"] != nil || p["capture_content"] != true || p["capture_agent"] != false {
		t.Fatal(p)
	}
	if dst, e := resolve(t.Context(), scope); e != nil || dst.Endpoint != "" {
		t.Fatal("deleted config exported", e)
	}
}

func TestTraceAgentLifecycle(t *testing.T) {
	type obj = map[string]any
	h := shareHost(t, `{"nodes":[]}`)
	h.svc.TraceVerifier = &projectVerifier{}
	agent := h.JSON("POST", "agent", obj{"name": "Traced"}, 201)
	root := "agent/" + agent["id"].(string) + "/trace"
	cfg := root + "-config"
	read := cfg + "?tracing_provider=langfuse"
	form := obj{"public_key": "private-public", "secret_key": "private-secret", "host": "https://lf.example.test"}
	save := obj{"tracing_provider": "langfuse", "tracing_config": form}
	h.JSON("POST", cfg, save, 201)
	if h.JSON("GET", root, nil, 200)["enabled"] != false {
		t.Fatal("unexpected selection")
	}
	p := h.JSON("POST", root, obj{"enabled": true, "tracing_provider": "langfuse"}, 200)
	if p["capture_agent"] != true || p["enabled"] != true {
		t.Fatal(p)
	}
	record := h.JSON("GET", read, nil, 200)
	raw, _ := json.Marshal(record)
	if record["app_id"] != agent["app_id"] || strings.Contains(string(raw), "private") || len(record["configured_secrets"].([]any)) != 2 || record["tracing_config"].(obj)["project_url"] != "https://lf.example.test/project/lf-project" {
		t.Fatal("Agent config disclosure or scope")
	}
	form["public_key"] = ""
	form["secret_key"] = ""
	h.JSON("PATCH", cfg, save, 200)
	h.JSON("DELETE", read, nil, 204)
	if h.JSON("GET", root, nil, 200)["enabled"] != false {
		t.Fatal("deleted selection enabled")
	}
	if h.JSON("GET", "apps/"+h.app+"/trace", nil, 200)["enabled"] != false {
		t.Fatal("other app affected")
	}
}
