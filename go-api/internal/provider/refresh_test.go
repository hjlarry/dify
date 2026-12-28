package provider_test

import (
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/identity/consoletest"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/provider"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

func TestOAuthToolRefresh(t *testing.T) {
	ctx := t.Context()
	var count atomic.Int32
	var action atomic.Value
	action.Store(func() {})
	const plugin = "langgenius/demo"
	owner := uuid.NewString()
	credential := uuid.NewString()
	d := mock.New(t, func(w http.ResponseWriter, r *http.Request, call mock.Call) {
		switch call.Path {
		case "management/tool":
			schema := obj{"credentials_schema": []obj{{"type": "secret-input", "name": "access_token", "required": true}, {"type": "secret-input", "name": "refresh_token"}}, "client_schema": []obj{{"name": "client_secret", "type": "secret-input"}}}
			decl := obj{"identity": obj{"name": "demo"}, "oauth_schema": schema, "tools": []obj{{"identity": obj{"name": "lookup"}}}}
			mock.Reply(w, obj{"plugin_id": plugin, "plugin_unique_identifier": mock.Identifier, "provider": "demo", "declaration": decl})
		case "dispatch/oauth/refresh_credentials":
			count.Add(1)
			data := call.Body["data"].(obj)
			if call.Body["user_id"] != owner || call.Identifier != mock.Identifier || data["credentials"].(obj)["refresh_token"] != "first" || data["system_credentials"].(obj)["client_secret"] != "fixture" {
				t.Error("wrong credential snapshot")
			}
			action.Load().(func())()
			mock.Send(w, obj{"credentials": obj{"access_token": "new-access", "refresh_token": "rotated"}, "expires_at": time.Now().Add(time.Hour).Unix()})
		default:
			t.Error(call.Path)
			http.NotFound(w, r)
		}
	})
	c := consoletest.New(t, config.Config{PluginDaemonURL: d.URL, PluginDaemonKey: mock.Key, PluginDaemonTimeout: 5 * time.Second, Console: config.Console{RedisPrefix: "unit"}})
	s, client, err := provider.Register(c.Mux, c.Storage, c.Auth, c.Required)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	c.Start()
	c.Login()
	sc := domain.Scope{Tenant: c.Tenant, Account: c.Account}
	id, _ := domain.ToolID("demo")
	db := c.Storage.PG
	seal := func(values domain.Credentials, keys ...string) string {
		v, err := s.Vault.Encrypt(ctx, sc.Tenant, values, keys)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	params := seal(domain.Credentials{"client_secret": "fixture"}, "client_secret")
	pgtest.Exec(t, db, "INSERT INTO tool_oauth_tenant_clients(id,tenant_id,provider,plugin_id,encrypted_oauth_params) VALUES($1,$2,'demo',$3,$4)", uuid.NewString(), sc.Tenant, plugin, params)
	old := seal(domain.Credentials{"access_token": "expired", "refresh_token": "first"}, "access_token", "refresh_token")
	pgtest.Exec(t, db, "INSERT INTO tool_builtin_providers(id,user_id,tenant_id,provider,credential_type,encrypted_credentials,expires_at) VALUES($1,$2,$3,$4,'oauth2',$5,5)", credential, owner, sc.Tenant, id.String(), old)
	info := c.JSON("GET", ws+"tool-provider/builtin/demo/credential/info", nil, 200)
	if info["is_oauth_custom_client_enabled"] != true {
		t.Fatal("missing custom client")
	}
	lease := "unit:oauth:credential-refresh:tool:" + sc.Tenant + ":" + credential
	cache := "unit:tool_credentials:tenant_id:" + sc.Tenant + ":provider:" + id.String() + ":credential_id:" + credential + ":snapshot"
	if err = c.Storage.Redis.Set(ctx, cache, "stale", time.Hour).Err(); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			req, err := s.ResolveTool(ctx, sc, id, "lookup", "")
			if err != nil || req.Credentials["access_token"] != "new-access" || req.CredentialType != "oauth2" {
				t.Error("bad refresh", err)
			}
		})
	}
	wg.Wait()
	if count.Load() != 1 || c.Storage.Redis.Exists(ctx, lease, cache).Val() != 0 {
		t.Fatal("duplicate refresh or retained lease/cache", count.Load())
	}
	read := func() string {
		var raw string
		if err := db.QueryRow(ctx, "SELECT encrypted_credentials FROM tool_builtin_providers WHERE id=$1", credential).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		return raw
	}
	if raw := read(); raw == old || strings.Contains(raw, "new-access") {
		t.Fatal("bad refreshed storage")
	}
	reset := func() {
		pgtest.Exec(t, db, "UPDATE tool_builtin_providers SET encrypted_credentials=$1,expires_at=1 WHERE id=$2", old, credential)
	}
	reset()
	action.Store(func() {
		if err := c.Storage.Redis.Set(ctx, lease, "another-process", time.Minute).Err(); err != nil {
			t.Error(err)
		}
	})
	if _, err = s.ResolveTool(ctx, sc, id, "lookup", ""); !errors.Is(err, domain.ErrCredentialChanged) || read() != old || c.Storage.Redis.Get(ctx, lease).Val() != "another-process" {
		t.Fatal("lost lease changed state", err)
	}
	c.Storage.Redis.Del(ctx, lease)
	replaced := seal(domain.Credentials{"access_token": "reauthorized"}, "access_token")
	action.Store(func() {
		if _, err := db.Exec(ctx, "UPDATE tool_builtin_providers SET encrypted_credentials=$1,expires_at=-1 WHERE id=$2", replaced, credential); err != nil {
			t.Error(err)
		}
	})
	fresh, err := s.ResolveTool(ctx, sc, id, "lookup", "")
	if err != nil || fresh.Credentials["access_token"] != "reauthorized" || read() != replaced {
		t.Fatal("lost concurrent reauthorization", err)
	}
	reset()
	action.Store(func() {
		if _, err := db.Exec(ctx, "UPDATE tool_builtin_providers SET visibility='only_me' WHERE id=$1", credential); err != nil {
			t.Error(err)
		}
	})
	if _, err = s.ResolveTool(ctx, sc, id, "lookup", ""); !errors.Is(err, domain.ErrCredentialMissing) || read() != old {
		t.Fatal("revoked during refresh", err)
	}
}
