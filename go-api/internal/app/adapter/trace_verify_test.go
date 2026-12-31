package adapter

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

func TestTraceVerifyProjects(t *testing.T) {
	const tenant = "018f3784-ccba-7d14-b206-b70e12a1357b"
	const project = "02ff43b5-0f66-46ce-a461-179edba7dfab"
	var requests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != "GET" || r.Header.Get("Accept") != "application/json" {
			t.Error("unexpected verification request")
		}
		switch r.URL.Path {
		case "/base/api/public/projects":
			key, secret, ok := r.BasicAuth()
			if !ok || key != "key" || secret != "private" {
				t.Error("project credentials")
			}
			_, _ = fmt.Fprint(w, `{"data":[{"id":"a123"},{"id":"next"}]}`)
		case "/custom/api/v1/sessions":
			q := r.URL.Query()
			if q.Get("limit") != "1" || r.Header.Get("x-api-key") != "private" || r.Header.Get("Authorization") != "" {
				t.Error("session credentials")
			}
			if len(q) == 1 {
				_, _ = fmt.Fprintf(w, `[{"tenant_id":%q}]`, tenant)
				return
			}
			if q.Get("name") != "name & 空" || q.Get("include_stats") != "false" {
				t.Error("query", q)
			}
			_, _ = fmt.Fprintf(w, `[{"id":%q}]`, project)
		default:
			t.Error("unexpected path", r.URL.Path)
			w.WriteHeader(400)
		}
	}))
	defer server.Close()
	v := NewTraceVerifier()
	lf := provider.Credentials{"host": server.URL + "/base", "public_key": "key", "secret_key": "private"}
	if _, err := v.Verify(t.Context(), "langfuse", lf); !errors.Is(err, domain.ErrTraceVerify) || requests.Load() != 0 {
		t.Fatal("loopback destination allowed", err)
	}
	// The isolated TLS fixture supplies the only trusted test transport.
	v.client.Transport = server.Client().Transport
	cfg, err := v.Verify(t.Context(), "langfuse", lf)
	if err != nil || cfg["project_key"] != "a123" || lf["project_key"] != nil {
		t.Fatal("langfuse project", err)
	}
	ls := provider.Credentials{"endpoint": server.URL + "/custom/api/v1", "project": "name & 空", "api_key": "private"}
	got, err := v.Verify(t.Context(), "langsmith", ls)
	if err != nil || got["project_url"] != server.URL+"/custom/o/"+tenant+"/projects/p/"+project || requests.Load() != 3 {
		t.Fatal("langsmith project", err)
	}
}

func TestTraceVerifyFailures(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		switch strings.Split(r.URL.Path, "/")[1] {
		case "redirect":
			http.Redirect(w, r, "/other", http.StatusFound)
		case "timeout":
			<-r.Context().Done()
		case "auth":
			http.Error(w, "private", http.StatusUnauthorized)
		case "empty":
			_, _ = fmt.Fprint(w, `{"data":[]}`)
		case "bad":
			_, _ = fmt.Fprint(w, `{"data":[{}]}`)
		case "oversize":
			_, _ = fmt.Fprint(w, `{"data":[{"id":"large"}]}`+strings.Repeat(" ", 8<<20))
		default:
			t.Error("followed redirect")
		}
	}))
	defer server.Close()
	v := NewTraceVerifier()
	v.client.Transport = server.Client().Transport
	cases := []string{"redirect", "auth", "empty", "bad", "oversize", "timeout"}
	for _, kind := range cases {
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		if kind == "timeout" {
			v.client.Timeout = 100 * time.Millisecond
		}
		_, err := v.Verify(ctx, "langfuse", provider.Credentials{"host": server.URL + "/" + kind, "public_key": "public", "secret_key": "private"})
		cancel()
		if err != domain.ErrTraceVerify {
			t.Fatal("provider error escaped", kind, err)
		}
	}
	if requests.Load() != int32(len(cases)) {
		t.Fatal("verification retried or redirected", requests.Load())
	}
}

func TestTraceVerifyRegions(t *testing.T) {
	for raw, want := range map[string]string{"https://eu.api.smith.langchain.com": "https://eu.smith.langchain.com", "https://api.smith.langchain.com": "https://smith.langchain.com", "https://company.test/base/api": "https://company.test/base"} {
		if v, err := langsmithWeb(raw); err != nil || v != want {
			t.Fatal(raw, v, err)
		}
	}
}

func TestTraceVerifySessions(t *testing.T) {
	const id = "018f3784-ccba-7d14-b206-b70e12a1357b"
	for _, tc := range []struct{ tenant, project, want string }{
		{"[]", "[]", "https://smith.langchain.com"},
		{`[{"tenant_id":"` + id + `"}]`, "[]", "https://smith.langchain.com/o/" + id + "/projects"},
		{`[{"tenant_id":"bad"}]`, "[]", ""}, {"null", "[]", ""}, {"[]", "[{}]", ""}, {"[]", "invalid", ""},
	} {
		v := NewTraceVerifier()
		v.client.Transport = fetch(func(r *http.Request) (*http.Response, error) {
			raw := tc.tenant
			if r.URL.Query().Has("name") {
				raw = tc.project
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(raw))}, nil
		})
		result, err := v.Verify(t.Context(), "langsmith", provider.Credentials{"endpoint": "https://api.smith.langchain.com", "project": "p", "api_key": "key"})
		if tc.want == "" && err != domain.ErrTraceVerify || tc.want != "" && (err != nil || result["project_url"] != tc.want) {
			t.Fatal(tc, err)
		}
	}
}
