package provider_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/identity/consoletest"
	accounts "github.com/langgenius/dify/go-api/internal/identity/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/provider"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
	"github.com/langgenius/dify/go-api/internal/provider/usecase"
)

type checkDaemon struct {
	usecase.Daemon
	duringCheck func()
}

func (d checkDaemon) CheckTool(ctx context.Context, req domain.Dispatch) (domain.CredentialCheck, error) {
	result, err := d.Daemon.CheckTool(ctx, req)
	d.duringCheck()
	return result, err
}

func TestToolCredentialRuntime(t *testing.T) {
	const path = ws + "tool-provider/builtin/" + mock.Provider + "/"
	const secret = "0123456789"
	const key = "api_key"
	ctx := t.Context()
	d := mock.New(t, func(w http.ResponseWriter, r *http.Request, call mock.Call) {
		data, _ := call.Body["data"].(obj)
		credentials, _ := data["credentials"].(obj)
		switch call.Path {
		case "management/models":
			mock.Reply(w, []obj{})
		case "management/tool", "management/tools":
			if call.Path == "management/tool" && (call.Query.Get("plugin_id") != "langgenius/demo" || call.Query.Get("provider") != "demo") {
				t.Error("wrong tool provider")
			}
			decl := obj{"identity": obj{"name": "demo", "tags": []string{"search"}, "icon": "file.svg"}, "credentials_schema": []obj{{"name": key, "type": "secret-input", "required": true}}, "tools": []obj{{
				"identity": obj{"name": "lookup"}, "description": obj{"human": obj{"en_US": "Lookup"}},
				"parameters": []obj{
					{"name": "query", "options": nil}, {"name": "limit"},
					{"name": "mode", "options": []obj{{"value": "all"}}},
				},
			}}}
			row := obj{"tenant_id": call.Tenant, "provider": "demo", "plugin_id": "langgenius/demo", "plugin_unique_identifier": mock.Identifier, "declaration": decl}
			if call.Path == "management/tools" {
				if call.Query.Get("page") != "1" || call.Query.Get("page_size") != "256" {
					t.Error("wrong page")
				}
				public := obj{"tenant_id": call.Tenant, "provider": "public", "plugin_id": "langgenius/demo", "plugin_unique_identifier": mock.Identifier, "declaration": obj{"identity": obj{"name": "public"}, "tools": []obj{}}}
				mock.Reply(w, []obj{row, public})
			} else {
				mock.Reply(w, row)
			}
		case "dispatch/tool/validate_credentials":
			mock.Send(w, obj{"result": credentials[key] == secret})
		case "dispatch/tool/invoke":
			if call.Identifier != mock.Identifier || data["credential_type"] != "api-key" || credentials[key] != secret || data["tool"] != "lookup" {
				t.Error("wrong runtime credentials or plugin identity")
			}
			mock.Send(w, obj{"type": "text", "message": obj{"text": "ok"}})
		default:
			t.Error(call.Path)
			http.NotFound(w, r)
		}
	})
	c := consoletest.New(t, config.Config{PluginDaemonURL: d.URL, PluginDaemonKey: mock.Key, PluginDaemonTimeout: time.Second * 3})
	svc, client, err := provider.Register(c.Mux, c.Storage, c.Auth, c.Required)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	c.Start()
	c.Login()
	scope := domain.Scope{Tenant: c.Tenant, Account: c.Account}
	id, _ := domain.ToolID("demo")
	add := func(value string, want int) string {
		result := c.JSON("POST", path+"add", obj{"type": "api-key", "credentials": obj{key: value}}, want)
		id, _ := result["id"].(string)
		return id
	}
	checkCatalog := func(want string) {
		t.Helper()
		raw := c.Do("GET", "/console/api/"+ws+"tools/builtin", "", nil, 200)
		var list []obj
		if json.Unmarshal(raw, &list) != nil || len(list) != 6 || strings.Contains(string(raw), secret) {
			t.Fatal("invalid catalog or plaintext secret")
		}
		for i, provider := range []string{"audio", "code", "time", "webscraper"} {
			if list[i]["id"] != provider || len(list[i]["tools"].([]any)) != []int{2, 1, 5, 1}[i] || list[i]["plugin_id"] != nil {
				t.Fatal(list[i])
			}
		}
		for _, suffix := range []string{"", "?type=builtin&provider=audio"} {
			raw := c.Do("GET", "/console/api/"+ws+"tool-providers"+suffix, "", nil, 200)
			var providers []obj
			if json.Unmarshal(raw, &providers) != nil || len(providers) != len(list) || strings.Contains(string(raw), secret) || strings.Contains(string(raw), "01******89") {
				t.Fatal("invalid provider list")
			}
			for i, row := range providers {
				if row["id"] != list[i]["id"] || len(row["tools"].([]any)) != 0 || row["is_team_authorization"] != list[i]["is_team_authorization"] || row["allow_delete"] != list[i]["allow_delete"] {
					t.Fatal(row)
				}
			}
			if providers[4]["team_credentials"].(obj)[key] != "" || providers[4]["plugin_unique_identifier"] != mock.Identifier {
				t.Fatal("missing blank credential field or version")
			}
		}
		current, public := list[4], list[5]
		params := current["tools"].([]any)[0].(obj)["parameters"].([]any)
		if len(params) != 3 || len(params[0].(obj)["options"].([]any)) != 0 ||
			len(params[1].(obj)["options"].([]any)) != 0 || params[2].(obj)["options"].([]any)[0].(obj)["value"] != "all" {
			t.Fatal("missing parameter options", params)
		}
		if current["id"] != mock.Provider || current["team_credentials"].(obj)[key] != want || current["is_team_authorization"] != (want != "") ||
			current["tools"].([]any)[0].(obj)["labels"].([]any)[0] != "search" || !strings.Contains(current["icon"].(string), c.Tenant) ||
			public["is_team_authorization"] != true || public["allow_delete"] != false {
			t.Fatal(list)
		}
	}
	checkCatalog("")
	add("invalid", 400)
	first := add(secret, 200)
	second := add(secret, 200)
	if first == second || uuid.Validate(second) != nil {
		t.Fatal("credential ids")
	}
	c.JSON("POST", path+"default-credential", obj{"id": second}, 200)
	c.JSON("POST", path+"update", obj{"credential_id": second, "credentials": obj{key: domain.Hidden}, "name": "Current"}, 200)
	checkCatalog("01******89")
	info := c.JSON("GET", path+"credential/info", nil, 200)
	top := info["credentials"].([]any)[0].(obj)
	if top["id"] != second || top["is_default"] != true || top["name"] != "Current" || top["credentials"].(obj)[key] != "01******89" {
		t.Fatal("masked default")
	}
	raw := c.Do("GET", "/console/api/"+path+"tools", "", nil, 200)
	var tools []obj
	if json.Unmarshal(raw, &tools) != nil || len(tools) != 1 || tools[0]["name"] != "lookup" || tools[0]["description"].(obj)["en_US"] != "Lookup" {
		t.Fatal(string(raw))
	}
	var stored string
	if err := c.Storage.PG.QueryRow(ctx, "SELECT encrypted_credentials FROM tool_builtin_providers WHERE id=$1", second).Scan(&stored); err != nil || strings.Contains(stored, secret) {
		t.Fatal("unsealed storage", err)
	}
	allowed := []string{"api-key"}
	denied := *svc
	denied.Vault = nil
	denied.Auth = &accounts.Console{Config: config.Config{Edition: "ENTERPRISE"}}
	var checks []string
	denied.Auth.Enterprise = mock.CredentialPolicy{Check: func(id, name string, kind commercial.CredentialType) error {
		if name != mock.Provider || kind != commercial.ToolCredential {
			t.Fatal("tool policy target", name, kind)
		}
		checks = append(checks, id)
		return commercial.ErrCredentialDenied
	}}
	if err := denied.CheckToolPolicy(ctx, scope, mock.Provider, ""); !errors.Is(err, commercial.ErrCredentialDenied) {
		t.Fatal(err)
	}
	if err := denied.CheckToolPolicy(ctx, domain.Scope{Tenant: uuid.NewString(), Account: scope.Account}, mock.Provider, second); !errors.Is(err, domain.ErrCredentialMissing) {
		t.Fatal("foreign policy target", err)
	}
	if err := denied.CheckToolPolicy(ctx, scope, "langgenius/demo/public", ""); err != nil {
		t.Fatal(err)
	}
	if req, err := denied.ResolveTool(ctx, scope, id, "lookup", ""); !errors.Is(err, commercial.ErrCredentialDenied) || req.Dispatch.Credentials != nil {
		t.Fatal("tool policy bypass", err)
	}
	if req, check, err := denied.ResolveTestTool(ctx, scope, id, "lookup", first, allowed); !errors.Is(err, commercial.ErrCredentialDenied) || check != nil || req.Dispatch.Credentials != nil {
		t.Fatal("test policy bypass", err)
	}
	if len(checks) != 3 || checks[0] != second || checks[1] != second || checks[2] != first {
		t.Fatal("wrong credential policy order", checks)
	}
	denied.Auth.Config.DisableRuntimeCredentialCheck = true
	denied.Vault = svc.Vault
	if req, err := denied.ResolveTool(ctx, scope, id, "lookup", first); err != nil || req.Dispatch.CredentialID != first || len(checks) != 3 {
		t.Fatal("runtime policy", err)
	}
	if err := denied.CheckToolPolicy(ctx, scope, mock.Provider, first); !errors.Is(err, commercial.ErrCredentialDenied) || len(checks) != 4 {
		t.Fatal("release policy", err)
	}
	if _, err := denied.ResolveTool(ctx, domain.Scope{Tenant: uuid.NewString(), Account: scope.Account}, id, "lookup", first); err == nil {
		t.Fatal("foreign credential")
	}
	tested, check, err := svc.ResolveTestTool(ctx, scope, id, "lookup", first, allowed)
	if err != nil || check == nil || check.Status != "valid" || tested.Dispatch.CredentialID != first || tested.Dispatch.Credentials[key] != secret {
		t.Fatal("explicit test selection", err)
	}
	beforeChecks := len(d.Calls())
	for _, tc := range []struct {
		scope domain.Scope
		value string
		kinds []string
		want  error
	}{
		{scope, "", allowed, domain.ErrCredentialMissing},
		{scope, uuid.NewString(), allowed, domain.ErrCredentialMissing},
		{scope, first, []string{"oauth2"}, domain.ErrCredentialType},
		{scope, first, nil, domain.ErrCredentialType},
		{domain.Scope{Tenant: uuid.NewString(), Account: scope.Account}, first, allowed, domain.ErrCredentialMissing},
	} {
		req, check, err := svc.ResolveTestTool(ctx, tc.scope, id, "lookup", tc.value, tc.kinds)
		if !errors.Is(err, tc.want) || check != nil || req.Dispatch.Credentials != nil {
			t.Fatal("selection bypass", err)
		}
	}
	if len(d.Calls()) != beforeChecks {
		t.Fatal("called provider for missing or incompatible selection")
	}
	original := svc.Daemon
	for _, tc := range []struct {
		change string
		want   error
	}{
		{"encrypted_credentials='replaced'", domain.ErrCredentialChanged},
		{"credential_type='oauth2'", domain.ErrCredentialType},
		{"visibility='partial_members',user_id=gen_random_uuid()", domain.ErrCredentialMissing},
	} {
		other := add(secret, 200)
		svc.Daemon = checkDaemon{original, func() {
			pgtest.Exec(t, c.Storage.PG, "UPDATE tool_builtin_providers SET "+tc.change+" WHERE id=$1", other)
		}}
		req, check, err := svc.ResolveTestTool(ctx, scope, id, "lookup", other, allowed)
		if !errors.Is(err, tc.want) || check != nil || req.Dispatch.Credentials != nil {
			t.Fatal("test selection changed during validation", err)
		}
		svc.Daemon = original
		pgtest.Exec(t, c.Storage.PG, "DELETE FROM tool_builtin_providers WHERE id=$1", other)
	}
	req, err := svc.ResolveTool(ctx, scope, id, "lookup", "")
	if err != nil {
		t.Fatal(err)
	}
	called := false
	err = client.InvokeTool(ctx, req, func(m domain.ToolMessage) error { called = m.Message["text"] == "ok"; return nil })
	if err != nil || !called {
		t.Fatal("invoke", err)
	}
	foreign := domain.Scope{Tenant: uuid.NewString(), Account: c.Account}
	if _, err = svc.ResolveTool(ctx, foreign, id, "lookup", second); !errors.Is(err, domain.ErrCredentialMissing) {
		t.Fatal("tenant mismatch", err)
	}
	if _, err = svc.ResolveTool(ctx, scope, id, "other", second); !errors.Is(err, domain.ErrMissing) {
		t.Fatal("tool not installed", err)
	}
	if _, err = svc.ResolveTool(ctx, scope, id, "lookup", uuid.NewString()); !errors.Is(err, domain.ErrCredentialMissing) {
		t.Fatal("pinned credential fell back to default", err)
	}
	pgtest.Exec(t, c.Storage.PG, "UPDATE tool_builtin_providers SET expires_at=1 WHERE id=$1", second)
	if _, err = svc.ResolveTool(ctx, scope, id, "lookup", ""); !errors.Is(err, domain.ErrCredentials) {
		t.Fatal("expired secret", err)
	}
	if _, err = svc.ResolveTool(ctx, scope, id, "lookup", first); err != nil {
		t.Fatal(err)
	}
	c.JSON("POST", path+"delete", obj{"credential_id": second}, 200)
	if _, err = svc.ResolveTool(ctx, scope, id, "lookup", ""); err != nil {
		t.Fatal(err)
	}
	pgtest.Exec(t, c.Storage.PG, "UPDATE tenant_account_joins SET role='normal' WHERE account_id=$1", c.Account)
	before := len(d.Calls())
	add(secret, 403)
	c.JSON("POST", path+"delete", obj{"credential_id": first}, 403)
	if len(d.Calls()) != before {
		t.Fatal("authorization after provider access")
	}
}
