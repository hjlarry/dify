package knowledge_test

import (
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

const sourceOAuth = "oauth/plugin/" + notionID + "/datasource/"
const consentLink = "https://oauth.example/authorize"

func enableSourceClient(c *fixture) {
	c.JSON("POST", sourceRoute+notionID+"/custom-client", object{"client_params": object{"client_id": "sample", "client_secret": "abc12345"}, "enable_oauth_custom_client": true}, 200)
}
func consent(t *testing.T, c *fixture, query string) string {
	t.Helper()
	out := c.JSON("GET", sourceOAuth+"get-authorization-url"+query, nil, 200)
	if len(out) != 1 || out["authorization_url"] != consentLink {
		t.Fatal("consent URL or leaked context")
	}
	u, _ := url.Parse(c.URL)
	for _, cookie := range c.Client.Jar.Cookies(u) {
		if cookie.Name == "context_id" {
			return cookie.Value
		}
	}
	t.Fatal("missing consent cookie")
	return ""
}

func sourceCallback(t *testing.T, c *fixture, nonce string, cookie bool) int {
	t.Helper()
	endpoint := c.URL + "/console/api/" + sourceOAuth + "callback?code=a%20b&state=a&state=b"
	if !cookie {
		endpoint += "&context_id=" + nonce
	}
	req, err := http.NewRequestWithContext(t.Context(), "GET", endpoint, nil)
	if err != nil {
		t.Error(err)
		return 0
	}
	if cookie {
		req.AddCookie(&http.Cookie{Name: "context_id", Value: nonce})
	}
	req.AddCookie(&http.Cookie{Name: "other", Value: "secret"})
	client := http.Client{CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }, Timeout: 10 * time.Second}
	res, err := client.Do(req)
	if err != nil {
		t.Error(err)
		return 0
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode == 302 && res.Header.Get("Location") != "/oauth-callback" {
		t.Error("redirect")
	}
	return res.StatusCode
}

func TestSourceOAuthConsentAndReauthorization(t *testing.T) {
	var calls atomic.Int32
	c := withSources(t, func(w http.ResponseWriter, r *http.Request, call mock.Call) {
		data := call.Body["data"].(object)
		if data["system_credentials"].(object)["client_secret"] != "abc12345" || data["redirect_uri"] != "/console/api/"+sourceOAuth+"callback" || call.Identifier != "langgenius/notion_datasource:1.0@abc" {
			t.Error("client resolution")
		}
		switch call.Path {
		case "dispatch/oauth/get_authorization_url":
			mock.Send(w, object{"authorization_url": consentLink})
		case "dispatch/oauth/get_credentials":
			raw, _ := hex.DecodeString(data["raw_http_request"].(string))
			if string(raw) != "GET /console/api/"+sourceOAuth+"callback?code=a%20b&state=a&state=b HTTP/1.1\r\nHost: localhost\r\n\r\n" {
				t.Error("leaked browser headers or context")
			}
			name, token := "first", "sample-private-secret"
			if calls.Add(1) > 1 {
				name, token = "renamed", "next-private-secret"
			}
			mock.Send(w, object{"metadata": object{"name": name, "avatar_url": name + ".svg"}, "credentials": object{"workspace_id": "one", "integration_secret": token, "refresh_token": "refresh-private-secret"}})
		default:
			t.Error(call.Path)
		}
	})
	enableSourceClient(c)
	nonce := consent(t, c, "?visibility=unknown")
	key := "oauth_proxy_context:" + nonce
	ttl, err := c.Storage.Redis.TTL(t.Context(), key).Result()
	if err != nil || ttl != domain.SourceAuthorizationTTL {
		t.Fatal(ttl, err)
	}
	const n = 8
	result := make(chan int, n)
	for i := range n {
		go func() { result <- sourceCallback(t, c, nonce, i%2 == 0) }()
	}
	codes := map[int]int{}
	for range n {
		codes[<-result]++
	}
	if codes[302] != 1 || codes[403] != n-1 || calls.Load() != 1 {
		t.Fatal(codes, calls.Load())
	}
	p, _ := domain.LookupSource("notion_datasource")
	a := domain.Scope{Tenant: c.Tenant, Account: c.Account}
	read := func() domain.SourceCredential {
		t.Helper()
		rows, err := c.svc.Store.VisibleSources(t.Context(), a, p)
		if err != nil || len(rows) != 1 {
			t.Fatal(len(rows), err)
		}
		v := rows[0]
		if v.AuthType != "oauth2" || v.Owner != a.Account || v.Visibility != "only_me" || v.Name != "first" || v.Expires != -1 || strings.Contains(v.Sealed, "private-secret") {
			t.Fatal("unexpected persisted grant")
		}
		return v
	}
	before := read()
	nonce = consent(t, c, "?visibility=all_team_members&credential_id="+before.ID)
	if got := sourceCallback(t, c, nonce, false); got != 302 {
		t.Fatal(got)
	}
	after := read()
	if after.ID != before.ID || after.Avatar == nil || *after.Avatar != "renamed.svg" || after.Sealed == before.Sealed {
		t.Fatal("reauthorization failed")
	}
}

func TestSourceOAuthIdentityAndMembership(t *testing.T) {
	var verified, revoked atomic.Bool
	var exchanged atomic.Int32
	entered, release := make(chan struct{}, 1), make(chan struct{})
	c := withSources(t, func(w http.ResponseWriter, r *http.Request, call mock.Call) {
		switch call.Path {
		case "management/fetch/manifest":
			if call.Query.Get("plugin_unique_identifier") != "langgenius/notion_datasource:1.0@abc" {
				t.Error("unverified package")
			}
			mock.Reply(w, object{"verified": verified.Load()})
		case "dispatch/oauth/get_authorization_url":
			if !verified.Load() || call.Body["data"].(object)["system_credentials"].(object)["client_secret"] != "system-sample" {
				t.Error("system credential access")
			}
			mock.Send(w, object{"authorization_url": consentLink})
		case "dispatch/oauth/get_credentials":
			exchanged.Add(1)
			if revoked.Load() {
				entered <- struct{}{}
				select {
				case <-release:
				case <-r.Context().Done():
					return
				}
			}
			mock.Send(w, object{"credentials": object{"integration_secret": "sample"}})
		default:
			t.Error(call.Path)
		}
	})
	ctx := t.Context()
	p, _ := domain.LookupSource("notion_datasource")
	pgtest.Exec(t, c.Storage.PG, `INSERT INTO datasource_oauth_params(id,plugin_id,provider,system_credentials) VALUES(gen_random_uuid(),$1,$2,'{"client_secret":"system-sample"}')`, p.Plugin, p.Name)
	c.JSON("GET", sourceOAuth+"get-authorization-url", nil, 404)
	verified.Store(true)
	for _, field := range []string{"plugin_id", "provider", "plugin_unique_identifier", "user_id", "oauth_flow", "subscription_builder_id"} {
		nonce := consent(t, c, "")
		k := "oauth_proxy_context:" + nonce
		data, err := c.Storage.Redis.Get(ctx, k).Bytes()
		var state object
		if err != nil || json.Unmarshal(data, &state) != nil || state["tenant_id"] != c.Tenant || state["user_id"] != c.Account {
			t.Fatal("context", err)
		}
		state[field] = "changed"
		data, _ = json.Marshal(state)
		if err = c.Storage.Redis.Set(ctx, k, data, time.Minute).Err(); err != nil {
			t.Fatal(err)
		}
		if got := sourceCallback(t, c, nonce, false); got != 403 {
			t.Fatal(field, got)
		}
	}
	if exchanged.Load() != 0 {
		t.Fatal("unauthorized exchange")
	}
	nonce := consent(t, c, "?visibility=all_team_members")
	revoked.Store(true)
	result := make(chan int, 1)
	go func() { result <- sourceCallback(t, c, nonce, true) }()
	select {
	case <-entered:
	case <-time.After(4 * time.Second):
		t.Fatal("no exchange")
	}
	pgtest.Exec(t, c.Storage.PG, `UPDATE tenant_account_joins SET role='normal' WHERE account_id=$1`, c.Account)
	close(release)
	if code := <-result; code != 403 {
		t.Fatal(code)
	}
	if rows, err := c.svc.Store.VisibleSources(ctx, domain.Scope{Tenant: c.Tenant, Account: c.Account}, p); err != nil || len(rows) != 0 {
		t.Fatal("grant created after revocation", err)
	}
}
