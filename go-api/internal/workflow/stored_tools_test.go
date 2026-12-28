package workflow_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/identity/consoletest"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/provider"
	pd "github.com/langgenius/dify/go-api/internal/provider/domain"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
	"github.com/langgenius/dify/go-api/internal/workflow/adapter"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
	"github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

func TestScopedStoredTools(t *testing.T) {
	d := mock.New(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		t.Error("unexpected plugin call", c.Path)
		w.WriteHeader(404)
	})
	c := consoletest.New(t, config.Config{PluginDaemonURL: d.URL, PluginDaemonKey: mock.Key, PluginDaemonTimeout: time.Second})
	s, client, err := provider.Register(c.Mux, c.Storage, c.Auth, c.Required)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	c.Start()
	c.Login()
	owner := domain.RunOwner{Tenant: c.Tenant, User: c.Account, Role: "account", Mode: "workflow", Run: "run", App: "app", Workflow: "published"}
	tools := adapter.ToolProviders{Builtin: usecase.BuiltinTools{Owner: owner, Resolver: s, Client: client}, Store: s.Store, Vault: s.Vault}
	ctx := t.Context()
	const secret = "stored-test-secret"
	creds, err := s.Vault.Encrypt(ctx, c.Tenant, pd.Credentials{"auth_type": "api_key_query", "api_key_value": secret}, []string{"api_key_value"})
	if err != nil || strings.Contains(creds, secret) {
		t.Fatal("invalid fixture", err)
	}
	api := uuid.NewString()
	pgtest.Exec(t, c.Storage.PG, "INSERT INTO tool_api_providers(id,tenant_id,user_id,name,schema,schema_type_str,tools_str,icon,credentials_str,description,custom_disclaimer) VALUES ($1,$2,$3,'api','{}','openapi',$4,'',$5,'','')", api, c.Tenant, c.Account, `[{"server_url":"http://127.0.0.1:1/restricted","method":"GET","operation_id":"lookup","parameters":[{"name":"q","required":true,"type":"string"}]}]`, creds)
	spec := nodes.ToolSpec{Provider: "api", ID: api, Name: "lookup"}
	binding, err := tools.Resolve(ctx, spec)
	if err != nil || !binding.Parameters["q"].Required {
		t.Fatal(err)
	}
	_, err = binding.Invoke(ctx, pd.Object{"q": "hello"}, func(pd.ToolMessage) error { return errors.New("unexpected dispatch") })
	if err == nil || strings.Contains(err.Error(), secret) || err.Error() != "Tool destination is not permitted" {
		t.Fatal("unprotected destination or leaked credential", err)
	}
	foreign := tools
	foreign.Builtin.Owner.Tenant = uuid.NewString()
	if _, err = foreign.Resolve(ctx, spec); !errors.Is(err, pd.ErrMissing) {
		t.Fatal("cross-tenant tool", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := tools.Resolve(cancelled, spec); err == nil {
		t.Fatal("resolved after cancellation")
	}
}
