package transport_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

const providerPath = "/console/api/oauth/provider"
const clientPayload = `{"client_id":"local","account_id":"another-account"}`
const registeredRedirect = "https://oauth.example.org/callback"
const describePayload = `{"client_id":"local","redirect_uri":"https://oauth.example.org/callback"}`

func registerLocalProvider(f *consoleFixture) {
	pgtest.Exec(f.t, f.db, `INSERT INTO oauth_provider_apps(id,client_id,client_secret,app_icon,app_label,redirect_uris,scope,auto_authorize)
 VALUES(gen_random_uuid(),'local','synthetic-secret','icon','{"en-US":"Demo"}','["https://oauth.example.org/callback"]','read:name',true),
 (gen_random_uuid(),'other','other-secret','other','{}','[]','read:name',false)`)
}

func providerAccount(f *consoleFixture, client, header string, status int) map[string]any {
	f.t.Helper()
	r := httptest.NewRequest("POST", providerPath+"/account", strings.NewReader(client))
	r.Header.Set("Content-Type", "application/json")
	if header != "" {
		r.Header.Set("Authorization", header)
	}
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, r)
	if w.Code != status || status == 401 && w.Header().Get("WWW-Authenticate") != "Bearer" || status != 401 && w.Header().Get("WWW-Authenticate") != "" {
		f.t.Fatalf("account status %d, want %d", w.Code, status)
	}
	return payload(w)
}

func TestConsoleProviderJourney(t *testing.T) {
	f := fixture(t)
	f.expect("POST", providerPath, describePayload, nil, 401)
	jar := f.setup()
	account := payload(f.expect("GET", "/identity", "", jar, 200))["account"]
	registerLocalProvider(f)
	for _, bad := range []string{`{}`, `{"client_id":"local"}`, `{"client_id":"local","redirect_uri":1}`} {
		f.expect("POST", providerPath, bad, nil, 422)
	}
	f.expect("POST", providerPath, `null`, nil, 400)
	f.expect("POST", providerPath, strings.Replace(describePayload, "local", "other", 1), nil, 400)
	f.expect("POST", providerPath, strings.Replace(describePayload, "local", "missing", 1), nil, 404)
	f.expect("POST", providerPath, strings.Replace(describePayload, "callback", "callback/other", 1), nil, 400)
	app := payload(f.expect("POST", providerPath, describePayload, nil, 200))
	if len(app) != 4 || app["scope"] != "read:name" || app["app_icon"] != "icon" || app["auto_authorize"] != true || app["app_label"].(map[string]any)["en-US"] != "Demo" {
		t.Fatal("unexpected provider presentation")
	}
	const auth = providerPath + "/authorize"
	f.expect("POST", auth, clientPayload, nil, 401)
	if w := f.send("POST", auth, clientPayload, jar, false); w.Code != 401 {
		t.Fatalf("csrf status %d", w.Code)
	}
	f.expect("POST", auth, `{"client_id":"none"}`, jar, 404)
	code := payload(f.expect("POST", auth, clientPayload, jar, 200))["code"].(string)
	grant := map[string]string{"client_id": "local", "grant_type": "authorization_code", "code": code, "redirect_uri": registeredRedirect, "client_secret": "synthetic-secret"}
	exchange := func(in map[string]string, status int) map[string]any {
		t.Helper()
		raw, err := json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		w := f.expect("POST", providerPath+"/token", string(raw), nil, status)
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("grant response must not be cached")
		}
		return payload(w)
	}
	for key, value := range map[string]string{"code": "", "grant_type": "password", "client_secret": "bad", "redirect_uri": registeredRedirect + "?x=1"} {
		original := grant[key]
		grant[key] = value
		exchange(grant, 400)
		grant[key] = original
	}
	pair := exchange(grant, 200)
	if len(pair) != 4 || pair["token_type"] != "Bearer" || pair["expires_in"] != float64(43200) {
		t.Fatal("unexpected token response")
	}
	if exchange(grant, 400)["message"] != "invalid code" {
		t.Fatal("reused code")
	}
	token := pair["access_token"].(string)
	info := providerAccount(f, clientPayload, " bEARER  "+token+" ", 200)
	if len(info) != 7 || info["id"] != account || !strings.EqualFold(info["email"].(string), "alice@example.org") || info["name"] != "Alice" || info["created_at"].(float64) <= 0 {
		t.Fatal("provider account fields")
	}
	providerAccount(f, `{"client_id":"other"}`, "Bearer "+token, 401)
	refresh := map[string]string{"client_id": "local", "grant_type": "refresh_token", "refresh_token": pair["refresh_token"].(string)}
	renewed := exchange(refresh, 200)
	if renewed["refresh_token"] != pair["refresh_token"] || renewed["access_token"] == token {
		t.Fatal("incorrect grant refresh")
	}
	for state, want := range map[string]string{"banned": "Account is banned.", "closed": "Account is not active."} {
		pgtest.Exec(t, f.db, `UPDATE accounts SET status=$1 WHERE id=$2`, state, account)
		if got := providerAccount(f, clientPayload, "Bearer "+renewed["access_token"].(string), 401); got["error"] != want {
			t.Fatal(state, got)
		}
	}
}

func TestConsoleProviderAuthentication(t *testing.T) {
	f := fixture(t)
	f.setup()
	registerLocalProvider(f)
	for header, want := range map[string]string{"": "Authorization header is required", "Bearer": "Invalid Authorization header format", "Basic x": "token_type is invalid", "Bearer invalid": "access_token or client_id is invalid"} {
		if got := providerAccount(f, clientPayload, header, 401); len(got) != 1 || got["error"] != want {
			t.Fatal(got)
		}
	}
	providerAccount(f, `{"client_id":"unknown"}`, "", 404)
	f.expect("POST", providerPath+"/token", `{"client_id":"local","grant_type":"refresh_token"}`, nil, 400)
	raw := fmt.Sprintf(`{"client_id":"local","grant_type":"refresh_token","refresh_token":%q}`, "unknown")
	f.expect("POST", providerPath+"/token", raw, nil, 400)
	w := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, providerPath, strings.NewReader(describePayload))
	f.mux.ServeHTTP(w, request)
	if w.Code != 415 {
		t.Fatal(w.Code)
	}
}
