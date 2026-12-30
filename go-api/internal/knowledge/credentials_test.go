package knowledge_test

import (
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/identity/consoletest"
	"github.com/langgenius/dify/go-api/internal/knowledge"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/provider"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

const (
	sourceRoute = "auth/plugin/datasource/"
	fireRoute   = sourceRoute + "langgenius/firecrawl_datasource/firecrawl"
	notionID    = "langgenius/notion_datasource/notion_datasource"
)

func withSources(t *testing.T, dispatch func(http.ResponseWriter, *http.Request, mock.Call)) *fixture {
	t.Helper()
	d := mock.New(t, func(w http.ResponseWriter, r *http.Request, call mock.Call) {
		row := func(name string, fields []object, oauth any) object {
			p, _ := domain.LookupSource(name)
			return object{"tenant_id": call.Tenant, "provider": name, "plugin_id": p.Plugin, "plugin_unique_identifier": p.Plugin + ":1.0@abc",
				"declaration": object{"identity": object{"name": name, "icon": "file.svg", "author": "Dify", "label": object{"en_US": "data"}}, "credentials_schema": fields, "oauth_schema": oauth}}
		}
		field := func(name string, secret bool) object {
			kind := "text-input"
			if secret {
				kind = "secret-input"
			}
			return object{"type": kind, "name": name, "required": true}
		}
		fire := row("firecrawl", []object{field("firecrawl_api_key", true), field("base_url", false)}, nil)
		notion := row("notion_datasource", []object{field("integration_secret", true)}, object{
			"client_schema":      []object{field("client_id", false), field("client_secret", true)},
			"credentials_schema": []object{field("integration_secret", true), field("refresh_token", true), field("workspace_id", false)},
		})
		declaration := notion["declaration"].(object)
		declaration["provider_type"] = "online_document"
		declaration["datasources"] = []object{{"identity": object{"name": "pages"}}}
		switch call.Path {
		case "management/datasources":
			mock.Reply(w, []object{fire, notion})
		case "management/datasource":
			for _, v := range []object{fire, notion} {
				if call.Query.Get("provider") == v["provider"] && call.Query.Get("plugin_id") == v["plugin_id"] {
					mock.Reply(w, v)
					return
				}
			}
			t.Error("unexpected provider")
		default:
			dispatch(w, r, call)
		}
	})
	c := consoletest.New(t, config.Config{PluginDaemonURL: d.URL, PluginDaemonKey: mock.Key, PluginDaemonTimeout: 5 * time.Second})
	p, client, err := provider.Register(c.Mux, c.Storage, c.Auth, c.Required)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	svc := knowledge.Register(c.Mux, c.Storage, c.Auth, c.Required, knowledge.Dependencies{SourcePlugins: client, Online: client, Vault: p.Vault})
	c.Start()
	c.Login()
	return &fixture{c, svc}
}

func TestDatasourceCredentialHTTP(t *testing.T) {
	const base = "https://service.example"
	const secret = "local-value-for-testing"
	var checked atomic.Int32
	c := withSources(t, func(w http.ResponseWriter, r *http.Request, call mock.Call) {
		if call.Path != "dispatch/datasource/validate_credentials" || call.Identifier != "langgenius/firecrawl_datasource:1.0@abc" {
			t.Error(call.Path)
			return
		}
		v := call.Body["data"].(object)["credentials"].(object)
		if v["firecrawl_api_key"] != secret || v["base_url"] != base {
			t.Error("validation used incorrect credential or URL")
		}
		checked.Add(1)
		mock.Send(w, object{"result": true})
	})
	c.addSourceCredential("firecrawl", uuid.NewString(), "only_me", "{}", false)
	c.JSON("POST", fireRoute, object{"name": "Crawl", "credentials": object{"base_url": base, "firecrawl_api_key": secret}}, 200)
	list := func() []any { return c.JSON("GET", fireRoute, nil, 200)["result"].([]any) }
	rows := list()
	if len(rows) != 1 {
		t.Fatal("visibility", len(rows))
	}
	v := rows[0].(object)
	id := v["id"].(string)
	var cipher string
	if err := c.Storage.PG.QueryRow(t.Context(), `SELECT encrypted_credentials->>'firecrawl_api_key' FROM datasource_providers WHERE id=$1`, id).Scan(&cipher); err != nil || len(cipher) < 32 || strings.Contains(cipher, secret) {
		t.Fatal("plaintext credential", err)
	}
	if v["name"] != "Crawl" || v["credential"].(object)["firecrawl_api_key"] != cipher[:6]+"************"+cipher[len(cipher)-2:] {
		t.Fatal("invalid projection")
	}
	for _, route := range []string{"list", "default-list"} {
		rows := c.JSON("GET", sourceRoute+route, nil, 200)["result"].([]any)
		p := rows[0].(object)
		if len(rows) != 2 || len(p["credential_schema"].([]any)) != 2 || len(p["credentials_list"].([]any)) != 1 || p["provider"] != "firecrawl" || p["icon"] != "file.svg" {
			t.Fatal("source list")
		}
	}
	update := func(url string, want int) {
		c.JSON("POST", fireRoute+"/update", object{"credential_id": id, "credentials": object{"base_url": url, "firecrawl_api_key": "[__HIDDEN__]"}}, want)
	}
	update("https://changed.example", 400)
	update(base, 201)
	if checked.Load() != 2 {
		t.Fatal("unexpected external validation count")
	}
	c.JSON("POST", fireRoute+"/default", object{"id": id}, 200)
	c.JSON("POST", fireRoute+"/update-name", object{"credential_id": id, "name": "new"}, 200)
	if got := list()[0].(object); got["is_default"] != true || got["name"] != "new" {
		t.Fatal("default or rename")
	}
	a, err := c.svc.WebAccess(t.Context(), domain.Scope{Tenant: c.Tenant, Account: c.Account}, "firecrawl")
	if err != nil || a.Key != secret || a.Base != base {
		t.Fatal("worker credentials", err)
	}
	c.JSON("POST", fireRoute+"/delete", object{"credential_id": id}, 200)
	if len(list()) != 0 {
		t.Fatal("credential retained")
	}
}

func TestDatasourceClientHTTP(t *testing.T) {
	c := withSources(t, func(w http.ResponseWriter, r *http.Request, call mock.Call) { t.Error(call.Path) })
	route := sourceRoute + notionID + "/custom-client"
	c.JSON("POST", route, object{"client_params": object{"client_id": "sample", "client_secret": "abc12345"}, "enable_oauth_custom_client": true}, 200)
	schema := func() object {
		return c.JSON("GET", sourceRoute+"list", nil, 200)["result"].([]any)[1].(object)["oauth_schema"].(object)
	}
	got := schema()
	if got["oauth_custom_client_params"].(object)["client_secret"] != "ab****45" || got["is_oauth_custom_client_enabled"] != true || !strings.HasSuffix(got["redirect_uri"].(string), "/"+notionID+"/datasource/callback") {
		t.Fatal("client schema")
	}
	c.JSON("POST", route, object{"enable_oauth_custom_client": false}, 200)
	if got = schema(); got["is_oauth_custom_client_enabled"] != false || got["oauth_custom_client_params"].(object)["client_id"] != "sample" {
		t.Fatal("disabled client")
	}
	c.JSON("DELETE", route, nil, 200)
	if got = schema(); got["oauth_custom_client_params"] != nil {
		t.Fatal("deleted client")
	}
}
