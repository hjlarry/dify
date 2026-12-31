package provider_test

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/provider/adapter"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
	"github.com/langgenius/dify/go-api/internal/provider/usecase"
)

func TestPluginMigrationInstall(t *testing.T) {
	real, other := uuid.NewString(), uuid.NewString()
	versions := map[string]string{}
	var plugins []string
	for n := range 66 {
		name := fmt.Sprintf("org/pkg%02d", n)
		plugins = append(plugins, name)
		versions[name] = name + ":1.0.0@0123456789abcdef0123456789abcdef"
	}
	market := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/plugins/download-url" {
			t.Error(r.URL.Path)
		}
		_, _ = io.WriteString(w, r.URL.Query().Get("unique_identifier"))
	}))
	defer market.Close()
	var mu sync.Mutex
	temporary := ""
	installs := map[string]map[string]obj{real: {}, other: {}}
	row := func(tenant, id string) obj {
		name, _, _ := strings.Cut(id, ":")
		return obj{"tenant_id": tenant, "plugin_id": name, "id": uuid.NewString(), "plugin_unique_identifier": id}
	}
	installs[real][plugins[0]] = row(real, plugins[0]+":0.1.2@0123456789abcdef0123456789abcdef")
	warm, attached, removed, uploads := 0, 0, 0, 0
	daemon := mock.New(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		mu.Lock()
		defer mu.Unlock()
		if temporary == "" {
			if c.Tenant == real || c.Tenant == other {
				t.Error("expected temporary tenant")
			}
			temporary = c.Tenant
			installs[temporary] = map[string]obj{}
		}
		byID := installs[c.Tenant]
		if byID == nil {
			t.Error("unknown tenant")
			http.NotFound(w, r)
			return
		}
		switch c.Path {
		case "management/install/upload/package":
			uploads++
			file, _, err := r.FormFile("dify_pkg")
			if err != nil {
				t.Error(err)
				http.Error(w, "missing package", 400)
				return
			}
			body, err := io.ReadAll(file)
			_ = file.Close()
			if err != nil || c.Tenant != temporary || r.FormValue("verify_signature") != "true" {
				t.Error("signature request", err)
			}
			mock.Reply(w, obj{"unique_identifier": string(body), "manifest": obj{"name": "example"}, "verification": obj{"authorized_category": "langgenius"}})
		case "management/fetch/manifest":
			mock.Reply(w, obj{"name": "example"})
		case "management/decode/from_identifier":
			mock.Reply(w, obj{"unique_identifier": c.Query.Get("plugin_unique_identifier"), "manifest": obj{"name": "example"}, "verification": obj{"authorized_category": "langgenius"}})
		case "management/install/tasks":
			mock.Reply(w, []obj{})
		case "management/install/identifiers":
			ids := c.Body["plugin_unique_identifiers"].([]any)
			if len(ids) == 0 || len(ids) > 64 || len(c.Body["metas"].([]any)) != len(ids) || c.Body["source"] != "marketplace" {
				t.Error("batch shape")
			}
			if c.Tenant == temporary {
				warm++
				if len(ids) > 8 {
					t.Error("large preparation batch")
				}
			} else {
				attached++
			}
			for _, v := range ids {
				id := v.(string)
				name, _, _ := strings.Cut(id, ":")
				if byID[name] != nil || versions[name] != id {
					t.Error("duplicate or wrong version", id)
				}
				byID[name] = row(c.Tenant, id)
			}
			mock.Reply(w, obj{"all_installed": true, "task_id": ""})
		case "management/installation/fetch/batch":
			rows := []obj{}
			for _, name := range c.Body["plugin_ids"].([]any) {
				if v := byID[name.(string)]; v != nil {
					rows = append(rows, v)
				}
			}
			mock.Reply(w, rows)
		case "management/uninstall":
			if c.Tenant != temporary {
				t.Error("attempted user removal")
			}
			for name, v := range byID {
				if v["id"] == c.Body["plugin_installation_id"] {
					delete(byID, name)
					removed++
					mock.Reply(w, true)
					return
				}
			}
			t.Error("unknown removal")
			mock.Reply(w, false)
		default:
			t.Error(c.Path)
			http.NotFound(w, r)
		}
	})
	var svc *usecase.Service
	serveConfigured(t, daemon, func(s *usecase.Service) {
		svc = s
		s.Auth.Config.Marketplace = true
		s.Packages = adapter.Packages{HTTP: market.Client(), MarketplaceURL: market.URL}
	})
	failed, err := svc.InstallPluginMigration(t.Context(), []domain.PluginInventory{{Tenant: real, Plugins: plugins}, {Tenant: other, Plugins: plugins[:1]}}, versions, 2)
	for _, tenant := range []string{real, other, other} {
		name := plugins[1]
		if err := svc.EnsureMigrationPlugin(t.Context(), tenant, name, versions[name]); err != nil {
			t.Fatal(err)
		}
	}
	if err := svc.EnsureMigrationPlugin(t.Context(), real, plugins[0], versions[plugins[0]]); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if err != nil || len(failed) != 0 || warm != 9 || attached != 4 || removed != 66 || uploads != 66 || len(installs[temporary]) != 0 || len(installs[real]) != 66 || len(installs[other]) != 2 {
		t.Fatal(warm, attached, removed, uploads, failed, err)
	}
	if !strings.Contains(installs[real][plugins[0]]["plugin_unique_identifier"].(string), ":0.1.2@") {
		t.Fatal("existing version changed")
	}
}
