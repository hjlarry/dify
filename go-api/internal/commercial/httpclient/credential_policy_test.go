package httpclient_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/commercial/httpclient"
	"github.com/langgenius/dify/go-api/internal/platform/config"
)

func TestCredentialPolicyContract(t *testing.T) {
	ctx := t.Context()
	manager := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.Header.Get("Plugin-Manager-Inner-Api-Secret-Key") != "policy" || r.Header.Get("Enterprise-Api-Secret-Key") != "" {
			t.Error("incorrect request headers")
			http.Error(w, "bad request", 400)
			return
		}
		var input map[string]any
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Error(err)
			return
		}
		id, _ := input["dify_credential_id"].(string)
		kind := float64(0)
		if id == "tool" {
			kind = 1
		}
		if !reflect.DeepEqual(input, map[string]any{"provider": "org/plugin/name", "dify_credential_id": id, "credential_type": kind}) {
			t.Error("policy received unexpected fields", input)
		}
		switch r.URL.Path {
		case "/v1/plugin-manager/inner/check-credential-policy-compliance", "/custom/check-credential-policy-compliance":
		default:
			t.Error(r.URL.Path)
		}
		switch id {
		case "model", "tool":
			_ = json.NewEncoder(w).Encode(map[string]bool{"result": true})
		case "denied":
			_ = json.NewEncoder(w).Encode(map[string]bool{"result": false})
		case "missing":
			_, _ = w.Write([]byte("{}"))
		case "unavailable":
			http.Error(w, `{"reason":"private"}`, http.StatusServiceUnavailable)
		default:
			t.Error("unexpected credential", id)
		}
	}))
	t.Cleanup(manager.Close)
	t.Setenv("DEPLOYMENT_EDITION", "ENTERPRISE")
	t.Setenv("ENTERPRISE_API_URL", manager.URL)
	t.Setenv("ENTERPRISE_API_SECRET_KEY", "ee")
	t.Setenv("ENTERPRISE_PLUGIN_MANAGER_API_SECRET_KEY", "policy")
	for _, endpoint := range []string{manager.URL, manager.URL + "/custom/"} {
		t.Setenv("ENTERPRISE_PLUGIN_MANAGER_API_URL", endpoint)
		_, ee, err := httpclient.New(config.LoadFromEnv())
		if err != nil {
			t.Fatal(err)
		}
		for id, want := range map[string]error{"model": nil, "tool": nil, "": nil, "denied": commercial.ErrCredentialDenied, "missing": commercial.ErrCredentialCheck, "unavailable": commercial.ErrCredentialCheck} {
			kind := commercial.ModelCredential
			if id == "tool" {
				kind = commercial.ToolCredential
			}
			if err := ee.CheckCredentialPolicy(ctx, id, "org/plugin/name", kind); !errors.Is(err, want) {
				t.Fatal(id, err)
			}
		}
		cancelled, cancel := context.WithCancel(ctx)
		cancel()
		if err := ee.CheckCredentialPolicy(cancelled, "model", "org/plugin/name", commercial.ModelCredential); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	}
	cfg := config.LoadFromEnv()
	cfg.PluginManagerURL = ""
	if _, _, err := httpclient.New(cfg); err == nil {
		t.Fatal("partial configuration accepted")
	}
	cfg.PluginManagerSecret = ""
	_, ee, err := httpclient.New(cfg)
	if err != nil || !errors.Is(ee.CheckCredentialPolicy(ctx, "model", "provider", commercial.ModelCredential), commercial.ErrCredentialCheck) {
		t.Fatal("missing policy silently allowed", err)
	}
	cfg.Edition = "COMMUNITY"
	_, community, err := httpclient.New(cfg)
	if err != nil || community.CheckCredentialPolicy(ctx, "model", "provider", commercial.ModelCredential) != nil {
		t.Fatal(err)
	}
}

func TestPluginRetentionContract(t *testing.T) {
	const id = "vendor/demo:1.0.0@abc"
	manager := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/v1/plugin-manager/inner/pre-uninstall-plugin" || r.Header.Get("Plugin-Manager-Inner-Api-Secret-Key") != "manager" || r.Header.Get("Enterprise-Api-Secret-Key") != "" {
			t.Error("wrong plugin manager request", r.URL.Path)
		}
		var in map[string]string
		if json.NewDecoder(r.Body).Decode(&in) != nil || len(in) != 2 || in["tenant_id"] == "" || in["plugin_unique_identifier"] != id {
			t.Error(in)
		}
		if in["tenant_id"] == "offline" {
			w.WriteHeader(503)
			return
		}
		_, _ = w.Write([]byte("{}"))
	}))
	defer manager.Close()
	cfg := config.Config{Edition: "ENTERPRISE", EnterpriseAPIURL: manager.URL, EnterpriseAPISecret: "ee", PluginManagerURL: manager.URL, PluginManagerSecret: "manager"}
	_, ee, err := httpclient.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := ee.RetainPluginVersion(t.Context(), "tenant", id); err != nil {
		t.Fatal(err)
	}
	if err := ee.RetainPluginVersion(t.Context(), "offline", id); err == nil {
		t.Fatal("missed upstream failure")
	}
}
