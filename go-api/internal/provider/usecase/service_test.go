package usecase_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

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
	keys := crypto.LocalKeys{Root: t.TempDir()}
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
