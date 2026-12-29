package provider_test

import (
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

func oauthDeclaration(call mock.Call) obj {
	row := triggerMetadata(call)
	d := row["declaration"].(obj)
	schema := obj{"client_schema": []obj{{"name": "client_id", "type": "text-input"}, {"name": "secret", "type": "secret-input"}},
		"credentials_schema": []obj{{"name": "token", "type": "secret-input", "required": true}}}
	if call.Path == "management/tool" {
		row["declaration"] = obj{"identity": d["identity"], "oauth_schema": schema, "tools": []obj{}}
	} else {
		d["subscription_constructor"].(obj)["oauth_schema"] = schema
	}
	return row
}

func TestPluginOAuthClientSettings(t *testing.T) {
	var verified atomic.Bool
	d := mock.New(t, func(w http.ResponseWriter, r *http.Request, call mock.Call) {
		switch call.Path {
		case "management/tool", "management/trigger":
			mock.Reply(w, oauthDeclaration(call))
		case "management/fetch/manifest":
			if call.Query.Get("plugin_unique_identifier") != mock.Identifier {
				t.Error("manifest identifier mismatch")
			}
			mock.Reply(w, obj{"verified": verified.Load()})
		default:
			t.Error(call.Path)
			http.NotFound(w, r)
		}
	})
	c := serve(t, d)
	c.Auth.Config.ConsoleAPIURL = "https://console.example/"
	c.Login()
	db := c.Storage.PG
	const tool = ws + "tool-provider/builtin/" + mock.Provider + "/oauth/"
	const params = tool + "custom-client"
	const schema = tool + "client-schema"
	const trigger = ws + "trigger-provider/demo/oauth/client"
	pgtest.Exec(t, db, `INSERT INTO trigger_oauth_system_clients(plugin_id,provider,encrypted_oauth_params) VALUES('langgenius/demo','demo','system')`)
	current := c.JSON("GET", trigger, nil, 200)
	if current["system_configured"] != false || current["configured"] != false || current["redirect_uri"] != "https://console.example/console/api/oauth/plugin/demo/trigger/callback" {
		t.Fatal(current)
	}
	verified.Store(true)
	if got := c.JSON("GET", trigger, nil, 200); got["system_configured"] != true || got["custom_configured"] != false {
		t.Fatal(got)
	}
	if got := c.JSON("GET", params, nil, 200); len(got) != 0 {
		t.Fatal(got)
	}
	body := obj{"client_params": obj{"client_id": "abc", "secret": "long-secret"}}
	c.JSON("POST", trigger, body, 200)
	c.JSON("POST", params, body, 200)
	one := c.JSON("GET", trigger, nil, 200)
	two := c.JSON("GET", schema, nil, 200)
	if one["custom_enabled"] != true || two["is_oauth_custom_client_enabled"] != true || two["is_system_oauth_params_exists"] != false || len(two["schema"].([]any)) != 2 {
		t.Fatal("wrong flags")
	}
	check := func(fields obj) {
		if fields["secret"] != "lo*******et" || fields["client_id"] != "abc" {
			t.Fatal("expected a masked client secret")
		}
	}
	check(one["params"].(obj))
	check(two["client_params"].(obj))
	check(c.JSON("GET", params, nil, 200))
	sealed := func() string {
		var raw string
		if err := db.QueryRow(t.Context(), `SELECT encrypted_oauth_params FROM tool_oauth_tenant_clients WHERE tenant_id=$1`, c.Tenant).Scan(&raw); err != nil || strings.Contains(raw, "long-secret") {
			t.Fatal("unencrypted tool client", err)
		}
		return raw
	}
	before := sealed()
	c.JSON("POST", params, obj{"client_params": obj{"client_id": "abc", "secret": "[__HIDDEN__]"}}, 200)
	if sealed() != before {
		t.Fatal("masked round trip would invalidate active connections")
	}
	c.JSON("POST", trigger, obj{"enabled": false}, 200)
	if got := c.JSON("GET", trigger, nil, 200); got["custom_enabled"] != false || got["custom_configured"] != false {
		t.Fatal("toggle-only trigger request should clear params")
	}
	c.JSON("POST", trigger, body, 200)
	if got := c.JSON("GET", trigger, nil, 200); got["custom_enabled"] != false || got["custom_configured"] != true {
		t.Fatal("toggle changed without request")
	}
	pgtest.Exec(t, db, "UPDATE tenant_account_joins SET role='editor' WHERE account_id=$1", c.Account)
	for _, path := range []string{trigger, params} {
		for _, verb := range []string{"GET", "POST", "DELETE"} {
			c.JSON(verb, path, body, 403)
		}
	}
	check(c.JSON("GET", schema, nil, 200)["client_params"].(obj))
	pgtest.Exec(t, db, "UPDATE tenant_account_joins SET role='admin' WHERE account_id=$1", c.Account)
	for _, path := range []string{trigger, params} {
		c.JSON("DELETE", path, nil, 200)
		c.JSON("DELETE", path, nil, 200)
	}
	if len(c.JSON("GET", params, nil, 200)) != 0 || c.JSON("GET", trigger, nil, 200)["custom_configured"] != false {
		t.Fatal("client not deleted")
	}
}
