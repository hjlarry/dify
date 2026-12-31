package provider_test

import (
	"encoding/json"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/provider/adapter"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/provider/repo"
)

func TestPluginUpgradeManifest(t *testing.T) {
	const id = "org/first"
	const pkg = id + ":1.4.2@0123456789abcdef0123456789abcdef"
	const miss = "org/missing"
	const prefix = "instance:plugin_autoupgrade_check_task:cached_plugin_snapshot:"
	const data = `{"org":"org","name":"first","latest_version":"1.4.2","latest_package_identifier":"` + pkg + `","latest_package_url":"https://market.example/p","plugin_id":"org/first"}`
	ctx := t.Context()
	cache := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: cache.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	store := repo.Store{Prefix: "instance", Cache: client}
	for _, tc := range []struct {
		status int
		body   string
		ok     bool
		count  int
	}{
		{503, `{}`, false, 0}, {200, `{"plugins":[]}`, true, 0}, {200, `{}`, true, 0},
		{200, `null`, false, 0}, {200, `{"plugins":null}`, false, 0}, {200, `{"plugins":[{}]}`, false, 0},
		{200, `{"plugins":[` + data + `,{"org":"org","name":"wrong","latest_version":"1.4.2","latest_package_identifier":"` + pkg + `","latest_package_url":"bad"}]}`, true, 1},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Dify-Version") != "1.21.1" || r.Header.Get("X-Api-Key") != "" {
				t.Error("unexpected headers")
			}
			switch r.Method + " " + r.URL.Path {
			case "GET /api/v1/dist/plugins/manifest.json":
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			case "POST /api/v1/plugins/batch":
				var in struct {
					IDs []string `json:"plugin_ids"`
				}
				if err := json.NewDecoder(r.Body).Decode(&in); err != nil || !slices.Equal(in.IDs, []string{id, miss}) {
					t.Error(err, in)
				}
				_ = json.NewEncoder(w).Encode(obj{"data": obj{"plugins": []obj{{"plugin_id": id, "latest_version": "1.4.2", "latest_package_identifier": pkg, "status": "active"}}}})
			default:
				t.Error(r.Method, r.URL.Path)
			}
		}))
		p := adapter.Packages{HTTP: server.Client(), MarketplaceURL: server.URL + "/"}
		rows, err := p.UpgradeSnapshots(ctx, nil)
		if (err == nil) != tc.ok || len(rows) != tc.count {
			t.Error(tc, err, rows)
		}
		if len(rows) == 1 {
			v := rows[0]
			if v.PluginID != id || v.Identifier != pkg || v.Version != "1.4.2" {
				t.Fatal(v)
			}
			if err := store.CacheUpgradeSnapshots(ctx, map[string]*domain.UpgradeSnapshot{id: &v, miss: nil}); err != nil {
				t.Fatal(err)
			}
			for key, want := range map[string]string{id: data, miss: "null"} {
				got, err := cache.Get(prefix + key)
				var stored, expected obj
				if err != nil || json.Unmarshal([]byte(got), &stored) != nil || json.Unmarshal([]byte(want), &expected) != nil || !reflect.DeepEqual(stored, expected) || cache.TTL(prefix+key) != time.Hour {
					t.Fatal(key, got, err)
				}
			}
			batch, err := p.UpgradeSnapshots(ctx, []string{id, miss})
			if err != nil || len(batch) != 1 || batch[0].PackageURL != server.URL+"/api/v1/plugins/download-url?unique_identifier="+url.QueryEscape(pkg) {
				t.Fatal(err, batch)
			}
		}
		server.Close()
	}
	if err := cache.Set(prefix+"org/wrong", data); err != nil {
		t.Error(err)
	}
	if err := cache.Set(prefix+"org/bad", "invalid"); err != nil {
		t.Error(err)
	}
	ids := []string{id, miss, "org/wrong", "org/bad", "org/notfound"}
	rows := store.CachedUpgradeSnapshots(ctx, ids)
	if len(rows) != 2 || rows[id] == nil || rows[id].Identifier != pkg || rows[miss] != nil {
		t.Fatal(rows)
	}
	if _, ok := rows[miss]; !ok {
		t.Fatal("negative entry missing")
	}
	cache.FastForward(time.Hour)
	if rows := store.CachedUpgradeSnapshots(ctx, ids); len(rows) != 0 {
		t.Fatal(rows)
	}
}
