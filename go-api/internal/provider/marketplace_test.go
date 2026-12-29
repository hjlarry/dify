package provider_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/provider/adapter"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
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
