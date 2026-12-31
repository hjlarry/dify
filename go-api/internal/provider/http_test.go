package provider_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/identity/consoletest"
	accounts "github.com/langgenius/dify/go-api/internal/identity/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/provider"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
	"github.com/langgenius/dify/go-api/internal/provider/usecase"
)

type obj = map[string]any

const ws = "workspaces/current/"

func serve(t *testing.T, d *mock.Daemon) *consoletest.Console {
	t.Helper()
	return serveConfigured(t, d, nil)
}

func serveConfigured(t *testing.T, d *mock.Daemon, configure func(*usecase.Service)) *consoletest.Console {
	t.Helper()
	c := consoletest.New(t, config.Config{PluginDaemonURL: d.URL, PluginDaemonKey: mock.Key, PluginDaemonTimeout: 5 * time.Second})
	svc, client, err := provider.Register(c.Mux, c.Storage, c.Auth, c.Required)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	if configure != nil {
		configure(svc)
	}
	c.Start()
	return c
}

func TestPluginRemoteInstallConfig(t *testing.T) {
	t.Setenv("PLUGIN_REMOTE_INSTALL_HOST", "")
	t.Setenv("PLUGIN_REMOTE_INSTALL_PORT", "")
	cfg := config.LoadFromEnv()
	if cfg.PluginRemoteHost != "localhost" || cfg.PluginRemotePort != 5003 {
		t.Fatal("invalid remote install defaults")
	}
	t.Setenv("PLUGIN_REMOTE_INSTALL_HOST", "remote.test")
	for _, raw := range []string{"127.0.0.1:5003:5003", "zero", "-1", "0", "70000"} {
		t.Setenv("PLUGIN_REMOTE_INSTALL_PORT", raw)
		auth := &accounts.Console{Config: config.LoadFromEnv()}
		if _, _, err := provider.Register(nil, nil, auth, nil); err == nil || !strings.Contains(err.Error(), "PLUGIN_REMOTE_INSTALL_PORT") {
			t.Fatal(raw, err)
		}
	}
	t.Setenv("PLUGIN_REMOTE_INSTALL_PORT", "5005")
	cfg = config.LoadFromEnv()
	if cfg.PluginRemoteHost != "remote.test" || cfg.PluginRemotePort != 5005 {
		t.Fatal("remote install server overrides")
	}
}

func TestConsoleModels(t *testing.T) {
	var outage atomic.Bool
	d := mock.New(t, func(w http.ResponseWriter, r *http.Request, call mock.Call) {
		if outage.Load() {
			http.Error(w, "provider unavailable", http.StatusServiceUnavailable)
			return
		}
		if !mock.Model(w, call) {
			t.Error(call.Path)
			http.NotFound(w, r)
		}
	})
	c := serve(t, d)
	list := ws + "model-providers"
	base := list + "/" + mock.Provider
	keys := base + "/credentials"
	models := base + "/models"
	def := ws + "default-model"
	c.JSON("GET", list, nil, 401)
	if len(d.Calls()) != 0 {
		t.Fatal("unauthenticated request reached daemon")
	}
	c.Login()
	if c.JSON("GET", def+"?model_type=llm", nil, 200)["data"] != nil {
		t.Fatal("default created on read")
	}
	cred := obj{"credentials": obj{"api_key": "unit-secret-123", "endpoint": "test"}}
	if c.JSON("POST", keys+"/validate", obj{"credentials": obj{"api_key": "invalid"}}, 200)["result"] != "error" {
		t.Fatal("validation result")
	}
	c.JSON("POST", keys, cred, 201)
	if c.JSON("POST", keys+"/validate", cred, 200)["result"] != "success" {
		t.Fatal("valid credentials rejected")
	}
	snapshot := c.JSON("GET", list+"?model_type=llm", nil, 200)
	b, _ := json.Marshal(snapshot)
	if strings.Contains(string(b), "unit-secret-123") || strings.Contains(string(b), "HYBRID:") {
		t.Fatal("credential leak")
	}
	row := snapshot["data"].([]any)[0].(obj)
	cfg := row["custom_configuration"].(obj)
	id := cfg["current_credential_id"].(string)
	if cfg["status"] != "active" || row["provider"] != mock.Provider {
		t.Fatal(cfg)
	}
	if got := c.JSON("GET", list+"/demo/credentials", nil, 200)["credentials"].(obj); got["api_key"] != "unit-s************23" {
		t.Fatal("obfuscation")
	}
	c.JSON("GET", keys+"?credential_id="+uuid.NewString(), nil, 404)
	c.JSON("PUT", keys, obj{"credential_id": id, "name": "Renamed", "credentials": obj{"api_key": domain.Hidden, "endpoint": "changed"}}, 200)
	summary := c.JSON("GET", list+"/summary", nil, 200)
	if len(summary["plugins"].(obj)) != 1 || summary["data"].([]any)[0].(obj)["custom_configuration"].(obj)["current_credential_name"] != "Renamed" {
		t.Fatal(summary)
	}
	if len(c.JSON("GET", models, nil, 200)["data"].([]any)) != 1 {
		t.Fatal("predefined models")
	}
	if len(c.JSON("GET", models+"/parameter-rules?model=test-chat", nil, 200)["data"].([]any)) != 1 {
		t.Fatal("parameter rules")
	}
	custom := obj{"model_type": "llm", "model": "custom", "credentials": obj{"api_key": "unit-custom-value"}}
	c.JSON("POST", models+"/credentials", custom, 201)
	customView := c.JSON("GET", models+"/credentials?model_type=llm&model=custom", nil, 200)
	balance := customView["load_balancing"].(obj)
	if balance["enabled"] != false || len(balance["configs"].([]any)) != 0 {
		t.Fatal("unexpected balancing options")
	}
	customKey := customView["current_credential_id"].(string)
	if customView["credentials"].(obj)["api_key"] != "unit-c************ue" {
		t.Fatal("custom key mask")
	}
	available := ws + "models/model-types/llm"
	if len(c.JSON("GET", available, nil, 200)["data"].([]any)[0].(obj)["models"].([]any)) != 2 {
		t.Fatal("custom model absent")
	}
	settings := obj{"model_settings": []obj{{"provider": mock.Provider, "model": "custom", "model_type": "llm"}}}
	c.JSON("POST", def, settings, 200)
	if c.JSON("GET", def+"?model_type=llm", nil, 200)["data"].(obj)["model"] != "custom" {
		t.Fatal("saved default")
	}
	outage.Store(true)
	if c.JSON("GET", def+"?model_type=llm", nil, 200)["data"].(obj)["model"] != "custom" {
		t.Fatal("lost default on daemon failure")
	}
	c.JSON("GET", list, nil, 502)
	outage.Store(false)
	c.JSON("PATCH", models+"/disable", custom, 200)
	c.JSON("POST", def, settings, 400)
	c.JSON("PATCH", models+"/enable", custom, 200)
	c.JSON("DELETE", models+"/credentials?model=custom", obj{"model_type": "llm", "model": "custom", "credential_id": customKey}, 400)
	c.JSON("DELETE", models+"/credentials?model_type=llm&model=custom&credential_id="+customKey, nil, 204)
	if saved := c.JSON("GET", models+"/credentials?model_type=llm&model=custom", nil, 200); len(saved["available_credentials"].([]any)) > 0 {
		t.Fatal("deleted custom credential still listed")
	}
	c.JSON("DELETE", models+"?model_type=llm&model=custom", nil, 204)
	c.JSON("POST", def, obj{"model_settings": []obj{}}, 200)
	if c.JSON("GET", def+"?model_type=llm", nil, 200)["data"] != nil {
		t.Fatal("did not clear default")
	}
	pgtest.Exec(t, c.Storage.PG, "UPDATE tenant_account_joins SET role='normal' WHERE account_id=$1", c.Account)
	before := len(d.Calls())
	c.JSON("GET", keys, nil, 403)
	c.JSON("POST", keys, cred, 403)
	c.JSON("POST", def, settings, 403)
	if len(d.Calls()) != before {
		t.Fatal("denied operation reached plugin daemon")
	}
	c.JSON("GET", list, nil, 200)
	pgtest.Exec(t, c.Storage.PG, "UPDATE tenant_account_joins SET role='owner' WHERE account_id=$1", c.Account)
	c.JSON("DELETE", keys, obj{"credential_id": id}, 204)
	if c.JSON("GET", keys, nil, 200)["credentials"] != nil {
		t.Fatal("deleted credential remains active")
	}
}
