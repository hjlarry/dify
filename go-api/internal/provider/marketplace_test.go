package provider_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/provider/adapter"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
	"github.com/langgenius/dify/go-api/internal/provider/transport"
	"github.com/langgenius/dify/go-api/internal/provider/usecase"
)

func TestPluginVersionCache(t *testing.T) {
	const path = ws + "plugin/list/latest-versions"
	const id = "langgenius/demo"
	const key = "plugin_service:latest_plugin:" + id
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) > 1 {
			w.WriteHeader(503)
			return
		}
		var in struct {
			IDs []string `json:"plugin_ids"`
		}
		if json.NewDecoder(r.Body).Decode(&in) != nil || len(in.IDs) != 2 || in.IDs[0] != id || in.IDs[1] != "other/missing" {
			t.Error(in)
		}
		plugin := obj{"plugin_id": id, "latest_version": "1.0.0", "latest_package_identifier": id + ":1.0.0@abc", "status": "active", "internal": "discard"}
		_ = json.NewEncoder(w).Encode(obj{"data": obj{"plugins": []obj{plugin}}})
	}))
	defer server.Close()
	d := mock.New(t, func(_ http.ResponseWriter, _ *http.Request, _ mock.Call) { t.Error("unexpected daemon request") })
	c := serveConfigured(t, d, func(s *usecase.Service) {
		s.Auth.Config.Marketplace = true
		s.Packages = adapter.Packages{HTTP: server.Client(), MarketplaceURL: server.URL}
	})
	c.Login()
	versions := func(ids ...string) obj { return c.JSON("POST", path, obj{"plugin_ids": ids}, 200)["versions"].(obj) }
	c.JSON("POST", path, obj{"plugin_ids": []string{"bad/id/x"}}, 400)
	ctx := t.Context()
	if err := c.Storage.Redis.Set(ctx, key, `{"plugin_id":"foreign/plugin","version":"9"}`, time.Minute).Err(); err != nil {
		t.Fatal(err)
	}
	got := versions(id, id, "other/missing")
	if len(got) != 2 || got["other/missing"] != nil {
		t.Fatal(got)
	}
	release := got[id].(obj)
	if len(release) != 6 || release["version"] != "1.0.0" || release["unique_identifier"] != id+":1.0.0@abc" {
		t.Fatal(release)
	}
	ttl, err := c.Storage.Redis.TTL(ctx, key).Result()
	if err != nil || ttl <= 4*time.Minute || ttl > 5*time.Minute {
		t.Fatal(ttl, err)
	}
	if got = versions(id); got[id] == nil || calls.Load() != 1 {
		t.Fatal(got, calls.Load())
	}
	if got = versions(id, "other/missing"); len(got) != 1 || got[id] == nil || calls.Load() != 2 {
		t.Fatal(got, calls.Load())
	}
	c.Auth.Config.Marketplace = false
	if got = versions(id, "other/missing"); len(got) != 2 || got[id] == nil || got["other/missing"] != nil || calls.Load() != 2 {
		t.Fatal(got, calls.Load())
	}
}

func TestOpenMarketplace(t *testing.T) {
	var offline atomic.Bool
	market := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if offline.Load() {
			w.WriteHeader(503)
			return
		}
		var body obj
		if json.NewDecoder(r.Body).Decode(&body) != nil || body["query"] != "translate" || body["category"] != "tool" || body["page_size"] != float64(2) {
			t.Error(body)
		}
		plugins := []obj{}
		for _, id := range []string{"vendor/one", "vendor/two"} {
			plugins = append(plugins, obj{"plugin_id": id, "latest_version": "1.2.0", "latest_package_identifier": id + ":1.2.0@aaa", "category": "tool", "label": obj{"zh_Hans": "翻译"}, "brief": obj{"en_US": "Translate"}, "install_count": 14})
		}
		plugins[0]["verification"] = obj{"authorized_category": "partner"}
		_ = json.NewEncoder(w).Encode(obj{"data": obj{"plugins": plugins, "total": 9}})
	}))
	defer market.Close()
	daemon := mock.New(t, func(w http.ResponseWriter, _ *http.Request, c mock.Call) {
		if c.Path != "management/list" || offline.Load() {
			t.Error(c.Path)
		}
		mock.Reply(w, obj{"list": []obj{{"tenant_id": c.Tenant, "plugin_id": "vendor/one", "plugin_unique_identifier": "vendor/one:1.0.0@aaa", "version": "1.0.0", "source": "github", "declaration": obj{}}}})
	})
	var run func(http.ResponseWriter, *http.Request, identity.OpenCaller)
	c := serveConfigured(t, daemon, func(s *usecase.Service) {
		s.Auth.Config.Marketplace = true
		s.Packages = adapter.Packages{HTTP: market.Client(), MarketplaceURL: market.URL}
		transport.API{Service: s}.RegisterOpenAPI(func(op string, _ identity.OpenPolicy, fn func(http.ResponseWriter, *http.Request, identity.OpenCaller)) {
			if op == "get.marketplace.plugin" {
				run = fn
			}
		})
	})
	c.Login()
	search := func(code int) obj {
		w := httptest.NewRecorder()
		req := httptest.NewRequest("GET", "/marketplace/plugins?query=translate&category=tool&limit=2", nil)
		run(w, req, identity.OpenCaller{Account: c.Account, Workspace: &identity.Workspace{ID: c.Tenant, Role: "owner"}})
		var got obj
		if w.Code != code || json.Unmarshal(w.Body.Bytes(), &got) != nil {
			t.Fatal(w.Code, w.Body.String())
		}
		return got
	}
	got := search(200)
	if got["has_more"] != true || got["total"] != float64(9) || got["page"] != float64(1) {
		t.Fatal(got)
	}
	hint := got["hints"].([]any)[0].(obj)
	input := hint["input"].(obj)
	if hint["op"] != "get.marketplace.plugin" || input["page"] != float64(2) || input["category"] != "tool" || input["workspace_id"] != c.Tenant || input["query"] != "translate" {
		t.Fatal(hint)
	}
	rows := got["data"].([]any)
	first, second := rows[0].(obj), rows[1].(obj)
	if first["installed_version"] != "1.0.0" || first["installed"] != true || first["authorized_category"] != "partner" || first["version"] != "1.2.0" || first["label"] != "翻译" || first["brief"] != "Translate" {
		t.Fatal(first)
	}
	if second["installed_version"] != nil || second["installed"] != false || second["authorized_category"] != nil {
		t.Fatal(second)
	}
	offline.Store(true)
	if got = search(503); got["code"] != "marketplace_unavailable" {
		t.Fatal(got)
	}
}

func TestMarketplacePackageRetry(t *testing.T) {
	const path = ws + "plugin/install/marketplace"
	const id = "langgenius/demo:1.1.0@0123456789abcdef0123456789abcdef"
	const task = "f7210a8c-c4ee-4583-a73f-2e36af74ff00"
	t.Setenv("SSRF_DEFAULT_MAX_RETRIES", "1")
	var downloads, uploads, installs atomic.Int32
	market := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Query().Get("unique_identifier") != id || r.Header.Get("X-Api-Key") != "" {
			t.Error("unexpected package request")
		}
		switch downloads.Add(1) {
		case 1:
			http.Error(w, "private upstream detail", http.StatusForbidden)
		case 2, 3:
			http.Error(w, "not a package", http.StatusTooManyRequests)
		case 4:
			http.Error(w, "transient", http.StatusBadGateway)
		default:
			_, _ = w.Write([]byte("fixture"))
		}
	}))
	defer market.Close()
	d := mock.New(t, func(w http.ResponseWriter, r *http.Request, call mock.Call) {
		switch call.Path {
		case "management/fetch/manifest":
			_ = json.NewEncoder(w).Encode(obj{"code": -500, "message": `{"error_type":"PluginNotFoundError","message":"absent"}`})
		case "management/install/upload/package":
			uploads.Add(1)
			file, _, err := r.FormFile("dify_pkg")
			if err != nil {
				t.Error(err)
				return
			}
			defer func() { _ = file.Close() }()
			if body, err := io.ReadAll(file); err != nil || string(body) != "fixture" {
				t.Error("invalid package", err)
			}
			mock.Reply(w, obj{"unique_identifier": id, "manifest": obj{"name": "demo"}})
		case "management/install/identifiers":
			installs.Add(1)
			mock.Reply(w, obj{"task_id": task, "all_installed": false})
		default:
			t.Error(call.Path)
		}
	})
	c := serveConfigured(t, d, func(s *usecase.Service) {
		s.Auth.Config.Marketplace = true
		p := s.Packages.(*adapter.Packages)
		p.HTTP, p.MarketplaceURL = market.Client(), market.URL
	})
	c.Login()
	body := obj{"plugin_unique_identifiers": []string{id}}
	for i, status := range []string{"403", "429"} {
		got := c.JSON("POST", path, body, 400)
		if got["code"] != "plugin_error" || got["message"] != "Failed to download file: HTTP "+status ||
			downloads.Load() != int32(1+2*i) || uploads.Load()+installs.Load() != 0 {
			t.Fatal(got, downloads.Load(), uploads.Load(), installs.Load())
		}
	}
	if got := c.JSON("POST", path, body, 200); got["task_id"] != task ||
		downloads.Load() != 5 || uploads.Load() != 1 || installs.Load() != 1 {
		t.Fatal(got, downloads.Load(), uploads.Load(), installs.Load())
	}
}
