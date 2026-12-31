package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/app/adapter"
	apprepo "github.com/langgenius/dify/go-api/internal/app/repo"
	apphttp "github.com/langgenius/dify/go-api/internal/app/transport"
	app "github.com/langgenius/dify/go-api/internal/app/usecase"
	"github.com/langgenius/dify/go-api/internal/identity"
	"github.com/langgenius/dify/go-api/internal/identity/consoletest"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/provider"
	pkgs "github.com/langgenius/dify/go-api/internal/provider/adapter"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/repo"
	workflowhttp "github.com/langgenius/dify/go-api/internal/workflow/transport"
)

func TestAppPluginDependencies(t *testing.T) {
	const plugin = "langgenius/gemini"
	const release = plugin + ":1.2.3@0123456789abcdef0123456789abcdef"
	const installed = "langgenius/demo:1.0.2@abc"
	const needed = "langgenius/demo:2.0.0-beta@def"
	type obj = map[string]any
	var outage, remote atomic.Bool
	d := mock.New(t, func(w http.ResponseWriter, r *http.Request, call mock.Call) {
		if outage.Load() {
			http.Error(w, "offline", http.StatusServiceUnavailable)
			return
		}
		switch call.Path {
		case "management/installation/missing":
			ids := call.Body["plugin_unique_identifiers"].([]any)
			if len(ids) == 1 && ids[0] == release {
				mock.Reply(w, []obj{{"plugin_unique_identifier": release, "current_identifier": nil}})
				return
			}
			if len(ids) != 2 || ids[0] != needed {
				t.Error(ids)
			}
			mock.Reply(w, []obj{{"plugin_unique_identifier": needed, "current_identifier": installed}})
		case "management/installation/fetch/batch":
			ids := call.Body["plugin_ids"].([]any)
			if len(ids) != 1 || ids[0] != "langgenius/demo" {
				t.Error(ids)
			}
			src := "github"
			if remote.Load() {
				src = "remote"
			}
			mock.Reply(w, []obj{{"tenant_id": call.Tenant, "source": src, "meta": obj{"repo": "test/repo", "package": "demo.difypkg", "version": "v1.0.2"}, "plugin_id": "langgenius/demo", "plugin_unique_identifier": installed}})
		default:
			t.Error(call.Path)
			http.NotFound(w, r)
		}
	})
	c := consoletest.New(t, config.Config{PluginDaemonURL: d.URL, PluginDaemonKey: mock.Key, PluginDaemonTimeout: time.Second * 4})
	plugins, daemon, err := provider.Register(c.Mux, c.Storage, c.Auth, c.Required)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(daemon.Close)
	svc := &app.Service{Auth: c.Auth, Plugins: plugins, Remote: adapter.NewRemote(), Apps: &apprepo.Store{Pool: c.Storage.PG, Cache: c.Storage.Redis, StoragePath: c.Auth.Config.StoragePath}}
	apphttp.API{Service: svc, Required: c.Required}.Register(c.Mux)
	_, tokens := identity.Register(nil, c.Auth.Config, c.Storage, c.Auth.SaaS, c.Auth.Enterprise)
	workflowhttp.API{Apps: svc, Required: c.Required, Tokens: tokens, Service: &workflow.Service{Runs: repo.Runs{Pool: c.Storage.PG}}}.Register(c.Mux)
	c.Start()
	c.Login()
	const doc = `version: 0.7.0
kind: app
app: {mode: chat, name: Chat}
model_config:
  model: {name: model, provider: demo, mode: chat, completion_params: {}}
dependencies:
- type: marketplace
  value: {marketplace_plugin_unique_identifier: "langgenius/demo:2.0.0-beta@def"}
- type: package
  value: {plugin_unique_identifier: "langgenius/other:1.0.1@ghi"}
`
	result := c.JSON("POST", "apps/imports", obj{"mode": "yaml-content", "yaml_content": doc}, 200)
	id := result["app_id"].(string)
	if got := c.JSON("GET", "apps/"+id+"/workflow-runs/"+id, nil, 400); got["code"] != "not_workflow_app" {
		t.Fatal(got)
	}
	check := "apps/imports/" + id + "/check-dependencies"
	export := "apps/" + id + "/export?format=yaml"
	missing := c.JSON("GET", check, nil, 200)["leaked_dependencies"].([]any)
	if len(missing) != 1 || missing[0].(obj)["current_identifier"] != installed || missing[0].(obj)["value"].(obj)["version"] != "2.0.0-beta" {
		t.Fatal(missing)
	}
	data := c.JSON("GET", export, nil, 200)["data"].(string)
	if !strings.Contains(data, installed) || !strings.Contains(data, "test/repo") || !strings.Contains(data, "github_plugin_unique_identifier") || strings.Contains(data, needed) {
		t.Fatal(data)
	}
	var lookups atomic.Int32
	market := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			IDs []string `json:"plugin_ids"`
		}
		if r.Method != "POST" || r.URL.Path != "/api/v1/plugins/batch" || json.NewDecoder(r.Body).Decode(&body) != nil || len(body.IDs) != 1 || body.IDs[0] != plugin {
			t.Error("unexpected marketplace lookup", r.Method, r.URL.Path, body.IDs)
			http.NotFound(w, r)
			return
		}
		lookups.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(obj{"data": obj{"plugins": []obj{{"plugin_id": plugin, "latest_version": "1.2.3", "latest_package_identifier": release, "status": "active"}}}})
	}))
	t.Cleanup(market.Close)
	c.Auth.Config.Marketplace = true
	plugins.Packages = pkgs.Packages{HTTP: market.Client(), MarketplaceURL: market.URL}
	const chat = `version: 0.1.5
kind: app
app: {mode: chat, name: Old}
model_config:
  model: {name: gemini-pro, provider: google, mode: chat, completion_params: {}}
`
	for _, version := range []string{"0.1.5", "0.1.6"} {
		result := c.JSON("POST", "apps/imports", obj{"mode": "yaml-content", "yaml_content": strings.Replace(chat, "0.1.5", version, 1)}, 200)
		if result["status"] != "completed-with-warnings" {
			t.Fatal(result)
		}
		check := c.JSON("GET", "apps/imports/"+result["app_id"].(string)+"/check-dependencies", nil, 200)
		deps := check["leaked_dependencies"].([]any)
		if lookups.Load() != 1 {
			t.Fatal("unexpected lookup count", lookups.Load())
		}
		if version == "0.1.6" {
			if len(deps) != 0 {
				t.Fatal(check)
			}
			continue
		}
		if len(deps) != 1 {
			t.Fatal(check)
		}
		dep := deps[0].(obj)
		value := dep["value"].(obj)
		if dep["type"] != "marketplace" || value["version"] != "1.2.3" || value["marketplace_plugin_unique_identifier"] != release {
			t.Fatal(check)
		}
	}

	remote.Store(true)
	c.JSON("GET", export, nil, 400)
	outage.Store(true)
	c.JSON("GET", check, nil, 503)
	c.JSON("GET", export, nil, 503)
	for _, call := range d.Calls() {
		if call.Tenant != c.Tenant {
			t.Fatal("wrong tenant")
		}
	}
	if list, err := plugins.InstalledPlugins(t.Context(), c.Tenant, nil); err != nil || len(list) != 0 {
		t.Fatal("empty plugin set made a network request")
	}
}
