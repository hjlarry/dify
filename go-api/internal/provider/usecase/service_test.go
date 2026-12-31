package usecase_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/commercial"
	accounts "github.com/langgenius/dify/go-api/internal/identity/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/crypto"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/provider/adapter"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
	"github.com/langgenius/dify/go-api/internal/provider/repo"
	"github.com/langgenius/dify/go-api/internal/provider/usecase"
)

func TestProviderConfiguration(t *testing.T) {
	ctx := t.Context()
	pg := pgtest.Open(t)
	keys := crypto.CredentialKeys{Root: t.TempDir()}
	sc := domain.Scope{Tenant: uuid.NewString(), Account: uuid.NewString()}
	public, err := keys.Create(ctx, sc.Tenant, false)
	if err != nil {
		t.Fatal(err)
	}
	pgtest.Exec(t, pg, "INSERT INTO tenants(id,name,encrypt_public_key) VALUES($1,'Test',$2)", sc.Tenant, public)
	d := mock.New(t, func(w http.ResponseWriter, r *http.Request, call mock.Call) {
		if call.Tenant != sc.Tenant {
			t.Error("unexpected workspace")
		}
		if call.Path == "management/models" && (call.Query.Get("page_size") != "256" || call.Query.Get("page") != "1") {
			t.Error("wrong provider pagination")
		}
		if strings.HasPrefix(call.Path, "dispatch/") && (call.Identifier != mock.Identifier || call.Plugin != "langgenius/demo") {
			t.Error("unbound plugin dispatch")
		}
		if !mock.Model(w, call) {
			t.Error(call.Path)
			http.NotFound(w, r)
		}
	})
	client, err := adapter.New(d.URL, mock.Key, time.Second*10)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	svc := usecase.Service{Auth: &accounts.Console{}, Daemon: client, Store: &repo.Store{Pool: pg}, Vault: repo.Vault{Pool: pg, Keys: keys}}
	read := func() usecase.Workspace {
		t.Helper()
		ws, err := svc.Workspace(ctx, sc)
		if err != nil {
			t.Fatal(err)
		}
		return ws
	}
	id, _ := domain.ParseID("demo")
	base := domain.Target{Provider: id}
	chat := domain.Target{Provider: id, Model: "test-chat", Type: "llm"}
	initial := read()
	if mode, err := svc.LLMMode(ctx, sc, chat); err != nil || mode != "chat" {
		t.Fatal(mode, err)
	}
	if _, err := svc.LLMMode(ctx, sc, domain.Target{Provider: id, Type: "llm", Model: "missing"}); !errors.Is(err, domain.ErrMissing) {
		t.Fatal(err)
	}
	if _, err := svc.LLMMode(ctx, sc, base); !errors.Is(err, domain.ErrInvalid) {
		t.Fatal(err)
	}
	if len(initial.List("llm", false)) != 1 || len(initial.List("rerank", false)) != 0 || initial.DefaultView("llm") != nil {
		t.Fatal("provider discovery")
	}
	if err := svc.SetDefaults(ctx, initial, []domain.Target{chat}); err == nil {
		t.Fatal("selected an unavailable model")
	}
	create := domain.Edit{Action: domain.Create, Target: base}
	if _, err := svc.Credential(ctx, initial, create, domain.Credentials{"api_key": "invalid"}, false); !errors.Is(err, domain.ErrValidation) {
		t.Fatal(err)
	}
	if len(read().Config.Saved) != 0 {
		t.Fatal("validation failure wrote a key")
	}
	secret := "test-secret-value"
	creds := domain.Credentials{"api_key": secret, "endpoint": "test"}
	if _, err := svc.Credential(ctx, initial, create, creds, true); err != nil || len(read().Config.Saved) > 0 {
		t.Fatal("validate-only", err)
	}
	cid, err := svc.Credential(ctx, initial, create, creds, false)
	if err != nil {
		t.Fatal(err)
	}
	current := read()
	if _, ok := current.Default("llm"); !ok || current.DefaultView("llm") != nil || len(read().Config.Defaults) > 0 {
		t.Fatal("runtime discovery wrote a default")
	}
	saved, _ := current.Config.Active(base)
	if strings.Contains(saved.Encrypted, secret) || saved.ID != cid {
		t.Fatal("credential was not encrypted")
	}
	for _, summary := range []bool{false, true} {
		raw, err := json.Marshal(current.List("", summary))
		if err != nil || strings.Contains(string(raw), secret) || strings.Contains(string(raw), "encrypted_config") || !strings.Contains(string(raw), cid) {
			t.Fatal("credential projection", err)
		}
	}
	masked, err := svc.Masked(ctx, current, base, cid)
	if err != nil || masked["api_key"] != "test-s************ue" || masked["endpoint"] != "test" {
		t.Fatal("mask", err)
	}
	_, err = svc.Credential(ctx, current, domain.Edit{Action: domain.Update, Target: base, ID: cid}, domain.Credentials{"api_key": domain.Hidden, "endpoint": "updated"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.SetDefaults(ctx, read(), []domain.Target{chat}); err != nil {
		t.Fatal(err)
	}
	if err := svc.CheckModel(ctx, sc, chat); err != nil {
		t.Fatal(err)
	}
	missing := chat
	missing.Model = "absent"
	if err := svc.CheckModel(ctx, sc, missing); !errors.Is(err, domain.ErrMissing) {
		t.Fatal("unknown model passed release check", err)
	}
	// The denied service has no vault. A decrypt before the policy check
	// would fail the test, even if no plaintext were returned to the caller.
	denied := svc
	denied.Vault = nil
	denied.Auth = &accounts.Console{}
	denied.Auth.Config.Edition = "ENTERPRISE"
	checks := 0
	denied.Auth.Enterprise = mock.CredentialPolicy{Check: func(id, provider string, kind commercial.CredentialType) error {
		checks++
		if id != cid || provider != mock.Provider || kind != commercial.ModelCredential {
			t.Fatal("model policy target", id, provider, kind)
		}
		return commercial.ErrCredentialDenied
	}}
	if err := denied.CheckModel(ctx, sc, chat); !errors.Is(err, commercial.ErrCredentialDenied) {
		t.Fatal(err)
	}
	if out, err := denied.Resolve(ctx, sc, chat); !errors.Is(err, commercial.ErrCredentialDenied) || out.Credentials != nil || checks != 2 {
		t.Fatal("policy not enforced on repeat", err, checks)
	}
	denied.Auth.Config.DisableRuntimeCredentialCheck = true
	denied.Vault = svc.Vault
	if m, err := denied.Resolve(ctx, sc, chat); err != nil || m.Name != "test-chat" || checks != 2 {
		t.Fatal("runtime-only selection", err, checks)
	}
	if err := denied.CheckModel(ctx, sc, chat); !errors.Is(err, commercial.ErrCredentialDenied) || checks != 3 {
		t.Fatal("publish policy must still apply", err, checks)
	}
	resolved, err := svc.Resolve(ctx, sc, domain.Target{Type: "llm"})
	if err != nil || resolved.Name != "test-chat" || resolved.Credentials["api_key"] != secret || resolved.Credentials["endpoint"] != "updated" {
		t.Fatal("did not reuse hidden secret", err)
	}
	reply, err := domain.Complete(ctx, client, domain.LLMRequest{Model: resolved, Messages: []domain.Object{{"role": "user", "content": "Hi"}}}, nil)
	if err != nil || reply.Text != "hello world" || reply.Usage["total_tokens"] != json.Number("7") {
		t.Fatal(err)
	}
	customized := domain.Target{Provider: id, Model: "custom", Type: "llm"}
	_, err = svc.Credential(ctx, read(), domain.Edit{Action: domain.Create, Target: customized}, domain.Credentials{"api_key": "custom secret"}, false)
	if err != nil {
		t.Fatal(err)
	}
	ws := read()
	models, err := svc.Models(ctx, ws, ws.Providers[0], "llm")
	if err != nil || len(models) != 2 || models[1]["model"] != "custom" || models[1]["fetch_from"] != "customizable-model" {
		t.Fatal(models, err)
	}
	if mode, err := svc.LLMMode(ctx, sc, customized); err != nil || mode != "chat" {
		t.Fatal(mode, err)
	}
	model, err := svc.Resolve(ctx, sc, customized)
	if err != nil || model.Credentials["api_key"] != "custom secret" {
		t.Fatal("custom credential resolution", err)
	}
	if err := svc.Store.SetEnabled(ctx, sc, chat, false); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Resolve(ctx, sc, chat); !errors.Is(err, domain.ErrCredentials) {
		t.Fatal("disabled model executed", err)
	}
}
func TestModerationCustomCredentials(t *testing.T) {
	ctx := t.Context()
	pg := pgtest.Open(t)
	keys := crypto.CredentialKeys{Root: t.TempDir()}
	sc := domain.Scope{Tenant: uuid.NewString(), Account: uuid.NewString()}
	public, err := keys.Create(ctx, sc.Tenant, false)
	if err != nil {
		t.Fatal(err)
	}
	pgtest.Exec(t, pg, "INSERT INTO tenants(id,name,encrypt_public_key) VALUES($1,'Test',$2)", sc.Tenant, public)
	const binding = "langgenius/openai:1.0.0@unit"
	type obj = domain.Object
	d := mock.New(t, func(w http.ResponseWriter, _ *http.Request, c mock.Call) {
		switch c.Path {
		case "management/models":
			decl := obj{"provider": "openai", "supported_model_types": []string{"moderation"}, "configurate_methods": []string{"predefined-model"}, "provider_credential_schema": obj{"credential_form_schemas": []obj{{"variable": "api_key", "type": "secret-input", "required": true}}}}
			mock.Reply(w, []obj{{"tenant_id": c.Tenant, "provider": "openai", "plugin_id": "langgenius/openai", "plugin_unique_identifier": binding, "declaration": decl}})
		case "dispatch/model/validate_provider_credentials":
			mock.Send(w, obj{"result": true})
		case "dispatch/moderation/invoke":
			data := c.Body["data"].(obj)
			creds, _ := data["credentials"].(obj)
			if c.Tenant != sc.Tenant || c.Identifier != binding || data["model"] != "omni-moderation-latest" || data["model_type"] != "moderation" || creds["api_key"] != "tenant-fixture" {
				t.Error("wrong moderation binding")
			}
			if data["text"] == "invalid" {
				mock.Send(w, obj{})
				return
			}
			mock.Send(w, obj{"result": data["text"] == "flag"})
		default:
			t.Error(c.Path)
		}
	})
	client, err := adapter.New(d.URL, mock.Key, time.Second*5)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	svc := usecase.Service{Auth: &accounts.Console{}, Daemon: client, Store: &repo.Store{Pool: pg}, Vault: repo.Vault{Pool: pg, Keys: keys}}
	app := uuid.NewString()
	check := func(value string) (bool, error) { return svc.Moderate(ctx, sc.Tenant, sc.Account, app, value) }
	if _, err := check("none"); !errors.Is(err, domain.ErrCredentials) {
		t.Fatal(err)
	}
	ws, err := svc.Workspace(ctx, sc)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := domain.ParseID("openai")
	_, err = svc.Credential(ctx, ws, domain.Edit{Action: domain.Create, Target: domain.Target{Provider: id}}, domain.Credentials{"api_key": "tenant-fixture"}, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"clean", "flag"} {
		if flagged, err := check(value); err != nil || flagged != (value == "flag") {
			t.Fatal(flagged, err)
		}
	}
	if _, err := check("invalid"); !errors.Is(err, domain.ErrProtocol) {
		t.Fatal(err)
	}
	if _, err := svc.Moderate(ctx, uuid.NewString(), sc.Account, app, "flag"); !errors.Is(err, domain.ErrCredentials) {
		t.Fatal(err)
	}
}
