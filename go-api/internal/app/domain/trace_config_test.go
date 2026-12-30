package domain

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

func TestTraceSubmission(t *testing.T) {
	type values = provider.Credentials
	old := values{"host": "https://sample.test/sub/", "public_key": "public-test-fixture", "secret_key": "value-1234", "project_key": "id"}
	keep := values{"host": " https://sample.test/sub ", "secret_key": "", "public_key": old.Masked(TraceSecrets("langfuse"))["public_key"], "project_key": "forged", "project_url": "http://hidden.test"}
	got, err := TraceSubmission("langfuse", keep, old)
	if err != nil || !reflect.DeepEqual(got, values{"host": "https://sample.test/sub", "public_key": "public-test-fixture", "secret_key": "value-1234"}) {
		t.Fatal("retaining keys", err)
	}
	keep["host"] = "https://other.test"
	for _, f := range []values{keep, {"host": "https://other.test", "public_key": "fresh"}, {"host": "https://sample.test/sub", "public_key": nil}, {}, {"host": "https://user@example.test", "secret_key": "a", "public_key": "b"}, {"host": "https://example.test?a=b", "secret_key": "a", "public_key": "b"}} {
		if _, err := TraceSubmission("langfuse", f, old); !errors.Is(err, ErrTraceInvalid) {
			t.Fatal("invalid or redirected keys accepted", err)
		}
	}
	got, err = TraceSubmission("langfuse", values{"host": "http://new.test/", "public_key": "p", "secret_key": "s"}, old)
	if err != nil || got["host"] != "http://new.test" {
		t.Fatal(err)
	}
	cfg, err := TraceSubmission("langsmith", values{"project": "Project", "api_key": " token ", "project_url": "ignore"}, nil)
	if err != nil || !reflect.DeepEqual(cfg, values{"project": "Project", "api_key": "token", "endpoint": "https://api.smith.langchain.com"}) {
		t.Fatal(err)
	}
	updated, err := TraceSubmission("langsmith", values{"project": "Next"}, cfg)
	if err != nil || updated["api_key"] != "token" || updated["project"] != "Next" {
		t.Fatal("project change", err)
	}
	for _, input := range []values{{"project": " "}, {"project": "Next", "endpoint": "http://example.test"}, {"project": "Next", "api_key": nil}, {"project": "Next", "endpoint": "https://another.test/"}} {
		if _, err := TraceSubmission("langsmith", input, cfg); !errors.Is(err, ErrTraceInvalid) {
			t.Fatal("invalid input", err)
		}
	}
}

func TestTracePresentation(t *testing.T) {
	row := TraceConfig{ID: "id", App: "app", Provider: "langfuse", Active: true, Created: time.Date(2026, 12, 1, 2, 3, 4, 0, time.UTC), Updated: time.Date(2026, 12, 1, 2, 3, 4, 321000000, time.UTC)}
	for _, c := range []struct {
		raw  string
		url  any
		keys []string
	}{
		{`{"host":"https://lf.test/","secret_key":"private", "public_key":"private2","project_key":"p","unknown":"private3"}`, "https://lf.test/project/p", []string{"public_key", "secret_key"}},
		{`{"secret_key":"private","public_key":"private2","project_url":"https://legacy.test/project/p"}`, "https://legacy.test/project/p", []string{"public_key", "secret_key"}},
		{`{"host":"https://user:private@lf.test","secret_key":"private","unexpected":"private3"}`, nil, []string{"secret_key"}},
	} {
		row.Encrypted = c.raw
		view, err := row.Present()
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(view)
		if strings.Contains(string(raw), "private") || !reflect.DeepEqual(view["configured_secrets"], c.keys) || view["tracing_config"].(View)["project_url"] != c.url ||
			view["created_at"] != "2026-12-01 02:03:04" || view["updated_at"] != "2026-12-01 02:03:04.321000" {
			t.Fatal("incorrect trace redaction")
		}
	}
	row.Encrypted = "null"
	if _, err := row.Present(); !errors.Is(err, ErrTraceProcessing) {
		t.Fatal(err)
	}
}
