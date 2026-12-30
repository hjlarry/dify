package transport_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/platform/crypto"
)

type deviceEnterprise struct {
	commercial.CommunityPorts
	status, state string
}

func (e *deviceEnterprise) SystemInfo(context.Context) (map[string]any, error) {
	return map[string]any{"License": map[string]any{"status": e.status}}, nil
}
func (e *deviceEnterprise) InitiateDeviceSSO(_ context.Context, state string) (string, error) {
	e.state = state
	return "https://idp.example/sso", nil
}

func (f *openFixture) deviceBrowser(action, cookie, csrf, body string, status int) *httptest.ResponseRecorder {
	f.t.Helper()
	method := "GET"
	if action == "approve-external" {
		method = "POST"
	}
	r := httptest.NewRequest(method, deviceRoot+action, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if csrf != "" {
		r.Header.Set("X-CSRF-Token", csrf)
	}
	if cookie != "" {
		r.AddCookie(&http.Cookie{Name: "device_approval_grant", Value: cookie})
	}
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, r)
	if w.Code != status || w.Header().Get("X-Frame-Options") != "DENY" || w.Header().Get("Content-Security-Policy") != "frame-ancestors 'none'" || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get(catHeader) != f.hash {
		f.t.Fatalf("device browser got status %d, want %d and protected response", w.Code, status)
	}
	return w
}

func TestDeviceSSOBrowser(t *testing.T) {
	f := openTest(t)
	ee := &deviceEnterprise{status: "active"}
	f.auth.Enterprise = ee
	cfg := &f.auth.Config
	cfg.KnownDeviceClients = "difyctl"
	cfg.ConsoleAPIURL = "https://api.example"
	cfg.ConsoleWebURL = "https://studio.example"
	cfg.SecretKey = "test-device"
	call := f.deviceBrowser
	for _, action := range []string{"sso-initiate", "sso-complete", "approval-context", "approve-external"} {
		call(action, "", "", "", 404)
	}
	cfg.Edition = "ENTERPRISE"
	cfg.EnterpriseEnabled = true
	ee.status = "expired"
	call("approval-context", "", "", "", 404)
	ee.status = "expiring"
	call("sso-initiate", "", "", "", 400)
	call("sso-initiate?user_code=UNKNOWN", "", "", "", 400)
	if w := call("approval-context", "", "", "", 401); !strings.Contains(w.Body.String(), "<p>no_session</p>") {
		t.Error("missing HTTP denial")
	}
	call("approve-external", "", "", `{}`, 400)
	call("approve-external", "", "", `{"user_code":"A"}`, 401)
	for _, q := range []string{"?sso_error=unsafe&user_code=abc%26x%3Dy", "?sso_assertion=private", ""} {
		w := call("sso-complete"+q, "", "", "", 302)
		if w.Header().Get("Location") != "/device?sso_error=sso_failed" || w.Header().Get("Set-Cookie") != "" {
			t.Fatal("unsafe error redirect")
		}
	}
	started := payload(f.expect("POST", deviceRoot+"code", clientStart, nil, 200))
	code := started["user_code"].(string)
	body := fmt.Sprintf(`{"user_code":%q}`, code)
	checkCookie := func(w *httptest.ResponseRecorder, age int) string {
		t.Helper()
		cookies := w.Result().Cookies()
		if len(cookies) != 1 {
			t.Fatal("unexpected cookie count")
		}
		c := cookies[0]
		if c.Name != "device_approval_grant" || c.Path != "/openapi/v1/oauth/device" || c.Domain != "" || !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.MaxAge != age || (age > 0) != (c.Value != "") {
			t.Fatal("wrong approval cookie policy")
		}
		return c.Value
	}
	init := call("sso-initiate?user_code="+strings.ToLower(code), "old", "", "", 302)
	if init.Header().Get("Location") != "https://idp.example/sso" || ee.state == "" {
		t.Fatal("SSO not initiated")
	}
	checkCookie(init, -1)
	assertion, err := crypto.IssueSharedJWT(map[string]any{"email": "guest@example.org", "issuer": "idp", "nonce": "n", "user_code": code}, cfg.SecretKey, "api.device_flow.external_subject_assertion", time.Now(), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	callback := "sso-complete?sso_assertion=" + url.QueryEscape(assertion)
	done := call(callback, "", "", "", 302)
	if done.Header().Get("Location") != "/device?sso_verified=1" {
		t.Fatal("SSO not confirmed")
	}
	cookie := checkCookie(done, 300)
	if w := call(callback, "", "", "", 302); w.Header().Get("Location") != "/device?sso_error=sso_failed&user_code="+code {
		t.Fatal("replayed callback")
	}
	call("approval-context", assertion, "", "", 401)
	view := payload(call("approval-context", cookie, "", "", 200))
	if len(view) != 5 || view["subject_email"] != "guest@example.org" || view["user_code"] != code || view["subject_issuer"] != "idp" {
		t.Fatal("incomplete approval context")
	}
	if _, err := time.Parse(time.RFC3339, view["expires_at"].(string)); err != nil {
		t.Fatal(err)
	}
	csrf := view["csrf_token"].(string)
	call("approve-external", cookie, "bad", body, 403)
	call("approve-external", cookie, csrf, `{"user_code":"bad"}`, 400)
	approved := call("approve-external", cookie, csrf, body, 200)
	if payload(approved)["status"] != "approved" {
		t.Fatal("approval not acknowledged")
	}
	checkCookie(approved, -1)
	call("approve-external", cookie, csrf, body, 409)
	token := payload(f.expect("POST", deviceRoot+"token", fmt.Sprintf(`{"device_code":%q,"client_id":"difyctl"}`, started["device_code"]), nil, 200))
	if token["subject_type"] != "external_sso" || token["account"] != nil || token["subject_email"] != "guest@example.org" || token["default_workspace_id"] != nil || len(token["workspaces"].([]any)) != 0 {
		t.Fatal("wrong external identity")
	}
	f.request("GET", "/workspaces", token["token"].(string), "", 403)
	for range 6 {
		call("approve-external", cookie, "bad", body, 403)
	}
	call("approve-external", cookie, csrf, body, 429)
	cfg.DeviceStartsPerIP = 1
	call("sso-initiate?user_code="+code, "", "", "", 429)
}
