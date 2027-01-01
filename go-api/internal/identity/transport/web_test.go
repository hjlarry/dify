package transport_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/identity/transport"
	"github.com/langgenius/dify/go-api/internal/platform/crypto"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

type webPolicy struct {
	commercial.CommunityPorts
	mode string
}

func (p *webPolicy) WebAppAccessMode(_ context.Context, app string) (string, error) {
	if app != appA || p.mode == "" {
		return "", errors.New("private policy error")
	}
	return p.mode, nil
}

func TestAnonymousPassportAdmission(t *testing.T) {
	f := fixture(t)
	db := f.db
	cfg := &f.auth.Config
	cfg.ConsoleWebURL = "https://example.test/console/"
	cfg.TrustedProxyCIDRs = "192.0.2.0/24"
	methods := transport.Console{Auth: f.auth}
	f.mux.HandleFunc("GET /api/site", methods.WebRequired(func(w http.ResponseWriter, r *http.Request) {
		sub, ok := domain.Web(r.Context())
		if !ok || sub.Tenant != tenant || sub.App != appA || sub.Linked {
			t.Error(sub)
		}
		httpserver.WriteJSON(w, 200, map[string]string{"session": sub.Session, "user": sub.User})
	}))
	pgtest.Exec(t, db, `INSERT INTO apps(id,tenant_id,name,mode,enable_site,enable_api,app_model_config_id) VALUES($1,$2,'Demo','chat',true,false,$3)`, appA, tenant, appC)
	pgtest.Exec(t, db, `INSERT INTO sites(app_id,title,code,default_language,customize_token_strategy,custom_disclaimer) VALUES ($1,'Demo','hello','en-US','not_allow','')`, appA)
	call := func(path, code, token, cookie string, status int) (map[string]any, *httptest.ResponseRecorder) {
		t.Helper()
		r := httptest.NewRequest("GET", "/api/"+path, nil)
		r.Header.Set("X-Forwarded-For", "198.51.100.5")
		if code != "" {
			r.Header.Set("X-App-Code", code)
		}
		if token != "" {
			r.Header.Set("X-App-Passport", token)
		}
		if cookie != "" {
			r.AddCookie(&http.Cookie{Name: "__Host-passport-hello", Value: cookie})
		}
		w := httptest.NewRecorder()
		f.mux.ServeHTTP(w, r)
		var doc map[string]any
		if w.Code != status || json.Unmarshal(w.Body.Bytes(), &doc) != nil {
			t.Fatalf("%s: %d want %d %s", path, w.Code, status, w.Body.String())
		}
		return doc, w
	}
	if d, w := call("system-features", "", "", "", 200); d["console_web_url"] != "https://example.test/console" || d["webapp_url"] != nil || w.Header().Get("Cache-Control") != "" {
		t.Fatal(d)
	}
	if d, w := call("passport", "", "", "", 401); d["message"] != "X-App-Code header is missing." || w.Header().Get("WWW-Authenticate") != `Bearer realm="api"` {
		t.Fatal(d, w.Header())
	}
	const notFound = `{"client_ip":"198.51.100.5","code":"app_not_found","message":"App not found.","status":404}`
	if _, w := call("passport", "hello", "", "", 404); w.Body.String() != notFound || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal(w.Body.String(), w.Header())
	}
	pgtest.Exec(t, db, "INSERT INTO app_model_configs(id,app_id) VALUES($1,$2)", appC, appA)
	// The SPA document preflight only accepts the 1.21.1 accessMode field.
	for _, query := range []string{"appCode=hello", "appId=" + appA} {
		if d, _ := call("webapp/access-mode?"+query, "", "", "", 200); d["accessMode"] != "public" || len(d) != 1 {
			t.Fatal(query, d)
		}
	}
	if _, w := call("webapp/access-mode?appCode=nope", "", "", "", 404); w.Body.String() != notFound {
		t.Fatal(w.Body.String())
	}
	status := func(query, token, cookie string, public, valid bool) {
		t.Helper()
		d, w := call("passport/status?"+query, "hello", token, cookie, 200)
		if d["logged_in"] != public || d["app_logged_in"] != valid || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("passport status: %v %v", d, w.Header())
		}
	}
	call("passport/status?app_code=nope", "", "", "", 404)
	call("passport/status?mode=invalid", "hello", "", "", 400)
	status("app_code=hello", "", "", true, false)
	status("mode=end_user", "", "", false, false)
	call("passport?mode=end_user", "hello", "", "", 403)
	d, w := call("passport?user_id=guest", "hello", "", "", 200)
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal(w.Header())
	}
	token := d["access_token"].(string)
	claims, err := crypto.VerifyHS256JWT(token, cfg.SecretKey, time.Now())
	if err != nil || len(claims) != 5 || claims["iss"] != appA || claims["sub"] != "Web API Passport" || claims["app_code"] != "hello" || claims["app_id"] != appA {
		t.Fatal(claims, err)
	}
	if d, _ = call("site", "hello", token, "", 200); d["session"] != "guest" || d["user"] != claims["end_user_id"] {
		t.Fatal(d)
	}
	status("app_code=hello&user_id=guest", token, "", true, true)
	status("user_id=other", token, "", true, false)
	status("mode=end_user", token, "", false, false)
	status("", token, "invalid", true, false)
	status("", "invalid", token, true, true)
	call("site", "hello", "invalid", token, 200)
	call("site", "hello", token, "invalid", 401)
	call("site", "hello", "", "", 401)
	call("site", "another", token, "", 401)
	policy := &webPolicy{}
	cfg.Edition = "ENTERPRISE"
	f.auth.Enterprise = policy
	for _, mode := range []string{"private", "private_all", "sso_verified"} {
		policy.mode = mode
		if d, _ := call("webapp/access-mode?appCode=hello", "", "", "", 200); d["accessMode"] != mode {
			t.Fatal(mode, d)
		}
		for _, path := range []string{"site", "passport"} {
			denied, _ := call(path, "hello", token, "", 401)
			if denied["code"] != "web_sso_auth_required" || denied["access_token"] != nil {
				t.Fatal(mode, path, denied)
			}
		}
		call("passport", "hello", "", "", 401)
		status("", token, "", false, false)
	}
	for _, mode := range []string{"", "unknown-private-policy"} {
		policy.mode = mode
		for _, path := range []string{"site", "passport", "passport/status", "webapp/access-mode?appCode=hello"} {
			blocked, _ := call(path, "hello", token, "", 503)
			if blocked["code"] != "web_app_access_unavailable" || blocked["message"] != "Web app access service is unavailable." || len(blocked) != 3 {
				t.Fatal(mode, path, blocked)
			}
		}
		call("passport", "hello", "", "", 503)
	}
	policy.mode = "public"
	call("site", "hello", token, "", 200)
	pgtest.Exec(t, db, "UPDATE end_users SET account_id=$1 WHERE app_id=$2", account, appA)
	call("site", "hello", token, "", 401)
	pgtest.Exec(t, db, "UPDATE sites SET status='disabled' WHERE code='hello'")
	if _, w = call("site", "hello", token, "", 404); w.Body.String() != notFound {
		t.Fatal(w.Body)
	}
	var n int
	if err = db.QueryRow(t.Context(), "SELECT count(*) FROM end_users").Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}
