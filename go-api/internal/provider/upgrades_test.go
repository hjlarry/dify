package provider_test

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/provider/adapter"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
	"github.com/langgenius/dify/go-api/internal/provider/usecase"
)

func TestScheduledPluginUpgrades(t *testing.T) {
	key := func(name, v string) string { return "org/" + name + ":" + v + "@0123456789abcdef0123456789abcdef" }
	const old, next = "1.2.3", "1.2.4"
	var fetches, batches, lists, downloads, uploads, upgrades atomic.Int32
	market := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/dist/plugins/manifest.json":
			if fetches.Add(1) == 1 {
				w.WriteHeader(503)
				return
			}
			var plugins []obj
			for _, name := range []string{"denied", "minor", "good"} {
				v := next
				if name == "minor" {
					v = "1.3.1"
				}
				plugins = append(plugins, obj{"org": "org", "name": name, "latest_version": v, "latest_package_identifier": key(name, v), "latest_package_url": "https://ignored.invalid/pkg"})
			}
			_ = json.NewEncoder(w).Encode(obj{"plugins": plugins})
		case "/api/v1/plugins/batch":
			batches.Add(1)
			var in struct {
				IDs []string `json:"plugin_ids"`
			}
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil || !slices.Equal(in.IDs, []string{"org/gone", "org/fallback"}) {
				t.Error(err, in)
			}
			_ = json.NewEncoder(w).Encode(obj{"data": obj{"plugins": []obj{{"plugin_id": "org/fallback", "status": "active", "latest_version": next, "latest_package_identifier": key("fallback", next)}}}})
		case "/api/v1/plugins/download-url":
			if r.URL.Query().Get("unique_identifier") != key("good", next) {
				t.Error("unexpected download")
			}
			downloads.Add(1)
			_, _ = w.Write([]byte("signed fixture"))
		default:
			t.Error(r.URL.Path)
		}
	}))
	defer market.Close()
	d := mock.New(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		switch c.Path {
		case "management/list":
			lists.Add(1)
			var plugins []obj
			for _, name := range []string{"denied", "minor", "excluded", "local", "other", "gone", "fallback", "good"} {
				kind, source := "tool", "marketplace"
				if name == "local" {
					source = "github"
				}
				if name == "other" {
					kind = "model"
				}
				plugins = append(plugins, obj{"plugin_id": "org/" + name, "plugin_unique_identifier": key(name, old), "tenant_id": c.Tenant, "version": old, "source": source, "declaration": obj{kind: obj{"name": name}}})
			}
			mock.Reply(w, obj{"list": plugins, "total": len(plugins), "has_more": false})
		case "management/fetch/manifest":
			if c.Query.Get("plugin_unique_identifier") == key("good", next) {
				_ = json.NewEncoder(w).Encode(obj{"code": -500, "message": `{"error_type":"PluginNotFoundError","message":"absent"}`})
				return
			}
			mock.Reply(w, obj{"name": "cached"})
		case "management/decode/from_identifier":
			id := c.Query.Get("plugin_unique_identifier")
			who := "langgenius"
			if id == key("denied", next) {
				who = "community"
			}
			mock.Reply(w, obj{"unique_identifier": id, "manifest": obj{"name": "cached"}, "verification": obj{"authorized_category": who}})
		case "management/install/upload/package":
			f, _, err := r.FormFile("dify_pkg")
			if err != nil {
				t.Error(err)
				return
			}
			defer func() { _ = f.Close() }()
			body, err := io.ReadAll(f)
			if err != nil || string(body) != "signed fixture" || r.FormValue("verify_signature") != "true" {
				t.Error("unexpected upload", err)
			}
			uploads.Add(1)
			mock.Reply(w, obj{"unique_identifier": key("good", next), "manifest": obj{"name": "good"}, "verification": obj{"authorized_category": "langgenius"}})
		case "management/install/upgrade":
			id, _ := c.Body["new_plugin_unique_identifier"].(string)
			plugin, _, _ := strings.Cut(strings.TrimPrefix(id, "org/"), ":")
			if (plugin != "good" && plugin != "fallback") || id != key(plugin, next) || c.Body["original_plugin_unique_identifier"] != key(plugin, old) {
				t.Error(c.Body)
			}
			upgrades.Add(1)
			mock.Reply(w, obj{"all_installed": true, "task_id": ""})
		default:
			t.Error(c.Path)
			http.NotFound(w, r)
		}
	})
	var s *usecase.Service
	c := serveConfigured(t, d, func(service *usecase.Service) {
		s = service
		s.Packages = adapter.Packages{HTTP: market.Client(), MarketplaceURL: market.URL}
	})
	c.Login()
	policy := &installationPolicy{EnterprisePort: c.Auth.Enterprise}
	policy.rule.Store(obj{"pluginInstallationScope": "official_only", "restrictToMarketplaceOnly": true})
	c.Auth.Enterprise = policy
	ctx, db := t.Context(), c.Storage.PG
	pgtest.Exec(t, db, "DELETE FROM tenant_plugin_auto_upgrade_strategies WHERE tenant_id=$1", c.Tenant)
	anchor := time.Now().UTC().Truncate(24 * time.Hour).Add(25 * time.Hour)
	schedule := func(enabled, success bool, n int) {
		t.Helper()
		c.Auth.Config.Marketplace = enabled
		if err := s.SchedulePluginUpgrades(ctx, anchor); (err == nil) != success {
			t.Fatal(err)
		}
		var got int
		if err := db.QueryRow(ctx, "SELECT count(*) FROM go_plugin_upgrades").Scan(&got); err != nil || got != n {
			t.Fatal(got, n, err)
		}
	}
	schedule(true, true, 0)
	other := uuid.NewString()
	pgtest.Exec(t, db, "INSERT INTO tenants(id,name) VALUES($1,'second')", other)
	for _, tenant := range []string{c.Tenant, other} {
		u := domain.UpgradeSettings{Setting: "fix_only", Time: 3600, Mode: "exclude", Include: []string{}, Exclude: []string{"org/excluded"}}
		if err := s.Store.SavePluginAutoUpgrade(ctx, tenant, "tool", u); err != nil {
			t.Fatal(err)
		}
	}
	schedule(false, true, 0)
	schedule(true, false, 0)
	if len(d.Calls()) != 0 {
		t.Fatal("fanout during outage")
	}
	schedule(true, true, 2)
	pgtest.Exec(t, db, "UPDATE go_plugin_upgrades SET available_at=now()")
	for range 2 {
		j, err := s.Store.ClaimPluginUpgrade(ctx)
		if err != nil || j == nil {
			t.Fatal(j, err)
		}
		if err := s.ProcessPluginUpgrade(ctx, *j); !errors.Is(err, domain.ErrForbidden) {
			t.Error(err)
		}
	}
	if j, err := s.Store.ClaimPluginUpgrade(ctx); j != nil || err != nil {
		t.Fatal(j, err)
	}
	if fetches.Load() != 2 || batches.Load() != 1 || lists.Load() != 2 || downloads.Load() != 2 || uploads.Load() != 2 || upgrades.Load() != 4 {
		t.Fatal(fetches.Load(), batches.Load(), lists.Load(), downloads.Load(), uploads.Load(), upgrades.Load())
	}
}
