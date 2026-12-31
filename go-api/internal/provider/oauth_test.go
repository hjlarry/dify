package provider_test

import (
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

const oauthTool = "oauth/plugin/" + mock.Provider + "/tool/"
const oauthHook = "oauth/plugin/" + mock.Provider + "/trigger/"
const oauthTrigger = ws + "trigger-provider/" + mock.Provider + "/subscriptions/"

func TestPluginOAuthGrant(t *testing.T) {
	var exchanges atomic.Int32
	var updated atomic.Bool
	const grant = "access-token-secret"
	const secret = "client-secret-here"
	const consent = "https://auth.example/authorize?state=opaque"
	d := mock.New(t, func(w http.ResponseWriter, r *http.Request, call mock.Call) {
		switch call.Path {
		case "management/tool", "management/trigger":
			row := oauthDeclaration(call)
			if updated.Load() {
				row["plugin_unique_identifier"] = "langgenius/demo:2.0.1@updated"
			}
			mock.Reply(w, row)
		case "dispatch/oauth/get_authorization_url", "dispatch/oauth/get_credentials":
			data := call.Body["data"].(obj)
			if call.Identifier != mock.Identifier || call.Plugin != "langgenius/demo" || data["provider"] != "demo" || data["system_credentials"].(obj)["secret"] != secret {
				t.Error("incorrect OAuth dispatch")
			}
			if strings.HasSuffix(call.Path, "authorization_url") {
				mock.Send(w, obj{"authorization_url": consent})
				return
			}
			exchanges.Add(1)
			raw, err := hex.DecodeString(data["raw_http_request"].(string))
			if err != nil || !strings.Contains(string(raw), "callback?code=a%2Bb&state=opaque HTTP/1.1") || strings.Contains(string(raw), "context_id") || strings.Contains(string(raw), "Cookie:") {
				t.Error("unexpected callback envelope")
			}
			mock.Send(w, obj{"credentials": obj{"token": grant}, "expires_at": 1845222333})
		default:
			t.Error(call.Path)
			http.NotFound(w, r)
		}
	})
	c := serve(t, d)
	c.Login()
	c.Auth.Config.ConsoleWebURL = "https://app.example/"
	db := c.Storage.PG
	const authorize = oauthTool + "authorization-url"
	const authorizeTrigger = oauthTrigger + "oauth/authorize"
	if denial := c.JSON("GET", authorize, nil, 403); denial["message"] != "no oauth available client config found for this tool provider" || denial["code"] != "forbidden" {
		t.Fatal(denial)
	}
	c.JSON("GET", authorizeTrigger, nil, 404)
	for _, path := range []string{ws + "tool-provider/builtin/" + mock.Provider + "/oauth/custom-client", ws + "trigger-provider/" + mock.Provider + "/oauth/client"} {
		c.JSON("POST", path, obj{"client_params": obj{"secret": secret}}, 200)
	}
	start := func(path string) (string, obj) {
		t.Helper()
		res := c.JSON("GET", path, nil, 200)
		if res["authorization_url"] != consent {
			t.Fatal("consent URL")
		}
		u, _ := url.Parse(c.URL)
		for _, cookie := range c.Client.Jar.Cookies(u) {
			if cookie.Name == "context_id" {
				if uuid.Validate(cookie.Value) != nil {
					t.Fatal("invalid cookie")
				}
				return cookie.Value, res
			}
		}
		t.Fatal("cookie missing")
		return "", nil
	}
	type response struct {
		status        int
		location      string
		code, message string
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	callback := func(path, nonce string) response {
		req, err := http.NewRequestWithContext(t.Context(), "GET", c.URL+"/console/api/"+path+"callback?code=a%2Bb&state=opaque", nil)
		if err != nil {
			t.Error(err)
			return response{}
		}
		if nonce != "" {
			req.AddCookie(&http.Cookie{Name: "context_id", Value: nonce})
		}
		res, err := client.Do(req)
		if err != nil {
			t.Error(err)
			return response{}
		}
		defer func() { _ = res.Body.Close() }()
		raw, _ := io.ReadAll(res.Body)
		if strings.Contains(string(raw), grant) || strings.Contains(string(raw), secret) {
			t.Error("callback leaked a credential")
		}
		result := response{status: res.StatusCode, location: res.Header.Get("Location")}
		if res.StatusCode >= 400 {
			var body obj
			if json.Unmarshal(raw, &body) != nil {
				t.Error("missing error body")
			}
			result.message, _ = body["message"].(string)
			result.code, _ = body["code"].(string)
		}
		return result
	}
	for _, tc := range []struct {
		nonce         string
		want          int
		code, message string
	}{
		{"", 403, "forbidden", "context_id not found"},
		{uuid.NewString(), 403, "forbidden", "Invalid context_id"},
		{"end-user." + uuid.NewString(), 400, "connection_oauth_failed", "OAuth authorization could not be completed. Start authorization again."},
	} {
		if result := callback(oauthTool, tc.nonce); result.status != tc.want || result.code != tc.code || result.message != tc.message {
			t.Fatal(result)
		}
	}
	nonce, out := start(authorize + "?visibility=partial_members")
	if len(out) != 1 {
		t.Fatal("unexpected tool fields")
	}
	result := make(chan response, 12)
	for range cap(result) {
		go func() { result <- callback(oauthTool, nonce) }()
	}
	key := ""
	for range cap(result) {
		got := <-result
		if got.status == 403 {
			if got.code != "forbidden" || got.message != "Invalid context_id" {
				t.Fatal(got)
			}
			continue
		}
		if got.status != 302 || key != "" {
			t.Fatal(got)
		}
		key = strings.TrimPrefix(got.location, "https://app.example/oauth-callback?connection_id=")
		if uuid.Validate(key) != nil {
			t.Fatal("unexpected redirect")
		}
	}
	if exchanges.Load() != 1 || key == "" {
		t.Fatal("multiple exchanges")
	}
	var name, visibility, raw string
	var expires int64
	if err := db.QueryRow(t.Context(), `SELECT name,visibility,encrypted_credentials,expires_at FROM tool_builtin_providers WHERE tenant_id=$1 AND user_id=$2 AND id=$3 AND credential_type='oauth2'`, c.Tenant, c.Account, key).Scan(&name, &visibility, &raw, &expires); err != nil || visibility != "only_me" || name != "AUTH 1" || strings.Contains(raw, grant) || expires != 1845222333 {
		t.Fatal("invalid OAuth grant", err)
	}

	nonce, _ = start(authorize)
	if callback(oauthHook, nonce).status != 403 || callback(oauthTool, nonce).status != 403 {
		t.Fatal("cross-use of one attempt")
	}
	nonce, _ = start(authorize)
	updated.Store(true)
	if result := callback(oauthTool, nonce); result.status != 403 || result.message != "Plugin changed during OAuth authorization; restart authorization" {
		t.Fatal("provider changed during consent", result)
	}
	updated.Store(false)
	nonce, _ = start(authorize)
	pgtest.Exec(t, db, "UPDATE tenant_account_joins SET role='editor' WHERE account_id=$1", c.Account)
	if callback(oauthTool, nonce).status != 403 {
		t.Fatal("tool permission revoked")
	}
	c.JSON("GET", authorize, nil, 403)
	nonce, out = start(authorizeTrigger)
	draft := out["subscription_builder_id"].(string)
	if out["subscription_builder"].(obj)["id"] != draft || len(out) != 3 {
		t.Fatal("draft missing")
	}
	got := callback(oauthHook, nonce)
	if got.status != 302 || got.location != "https://app.example/oauth-callback" || callback(oauthHook, nonce).status != 403 {
		t.Fatal(got)
	}
	payload, err := c.Storage.Redis.Get(t.Context(), "trigger:subscription:builder:"+draft).Bytes()
	var stored domain.TriggerDraft
	if err != nil || json.Unmarshal(payload, &stored) != nil || stored.Credentials["token"] != grant || stored.CredentialExpires == nil || *stored.CredentialExpires != 1845222333 {
		t.Fatal("draft grant missing", err)
	}
	masked := c.JSON("GET", oauthTrigger+"builder/"+draft, nil, 200)
	view, _ := json.Marshal(masked)
	if strings.Contains(string(view), grant) || exchanges.Load() != 2 {
		t.Fatal("unexpected exchange or unmasked view")
	}
	// An in-flight 1.21.1 tool grant has neither the flow nor the redirect key.
	pgtest.Exec(t, db, "UPDATE tenant_account_joins SET role='admin' WHERE account_id=$1", c.Account)
	nonce = uuid.NewString()
	state := obj{"user_id": c.Account, "tenant_id": c.Tenant, "plugin_id": "langgenius/demo", "provider": "demo", "visibility": "all_team_members", "plugin_unique_identifier": mock.Identifier}
	old, _ := json.Marshal(state)
	if err = c.Storage.Redis.Set(t.Context(), "oauth_proxy_context:"+nonce, old, domain.OAuthTTL).Err(); err != nil {
		t.Fatal(err)
	}
	if callback(oauthTool, nonce).status != 302 || exchanges.Load() != 3 {
		t.Fatal("legacy attempt rejected")
	}
	if err = db.QueryRow(t.Context(), `SELECT visibility FROM tool_builtin_providers WHERE tenant_id=$1 AND user_id=$2 AND name='AUTH 2'`, c.Tenant, c.Account).Scan(&visibility); err != nil || visibility != "all_team_members" {
		t.Fatal(err)
	}

}
