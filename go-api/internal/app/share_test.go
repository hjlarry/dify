package app_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/apptest"
	"github.com/langgenius/dify/go-api/internal/identity"
	"github.com/langgenius/dify/go-api/internal/identity/consoletest"
	"github.com/langgenius/dify/go-api/internal/knowledge"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/workflowtest"
)

type obj = map[string]any

type shared struct {
	*consoletest.Console
	w                     *workflow.Service
	guest                 *http.Client
	app, code, key, token string
}

func shareHost(t *testing.T, graph string) *shared {
	t.Helper()
	c, w := workflowtest.Host(t, "http://127.0.0.1:1", "testing")
	console, tokens := identity.Register(nil, c.Auth.Config, c.Storage, c.Auth.SaaS, c.Auth.Enterprise)
	apptest.Register(c, w, tokens.Store)
	knowledge.RegisterAppFiles(c.Mux, w.Knowledge.Files, tokens, console.WebRequired)
	h := &shared{Console: c, w: w, guest: &http.Client{Timeout: 15 * time.Second}, key: "app-" + uuid.NewString(), code: "shared"}
	h.app = workflowtest.Request(t, c, graph).Target.App
	pgtest.Exec(t, c.Storage.PG, `INSERT INTO sites(app_id,title,code,default_language,customize_token_strategy,custom_disclaimer) VALUES($1,'Site',$2,'zh-Hans','not_allow','notice')`, h.app, h.code)
	pgtest.Exec(t, c.Storage.PG, "INSERT INTO api_tokens(tenant_id,app_id,token,type) VALUES($1,$2,$3,'app')", h.Tenant, h.app, h.key)
	h.token = h.web("GET", "passport?user_id=guest", nil, 200)["access_token"].(string)
	return h
}

func (h *shared) request(method, path, media string, data io.Reader, service bool, status int) ([]byte, http.Header) {
	h.T.Helper()
	req, err := http.NewRequestWithContext(h.T.Context(), method, h.URL+path, data)
	if err != nil {
		h.T.Fatal(err)
	}
	if service {
		req.Header.Set("Authorization", "Bearer "+h.key)
	} else {
		req.Header.Set("X-App-Code", h.code)
		if h.token != "" {
			req.Header.Set("X-App-Passport", h.token)
		}
	}
	if media != "" {
		req.Header.Set("Content-Type", media)
	}
	resp, err := h.guest.Do(req)
	if err != nil {
		h.T.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != status {
		h.T.Fatalf("%s %s: %d, want %d, %.1000s %v", method, path, resp.StatusCode, status, raw, err)
	}
	return raw, resp.Header
}
func (h *shared) web(method, path string, body any, status int) obj {
	h.T.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		h.T.Fatal(err)
	}
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(raw)
	}
	b, _ := h.request(method, "/api/"+path, "application/json", reader, false, status)
	if status == 204 {
		return nil
	}
	var out obj
	if err = json.Unmarshal(b, &out); err != nil {
		h.T.Fatalf("%s: %.512s %v", path, b, err)
	}
	return out
}
