package transport_test

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const deviceRoot = "/openapi/v1/oauth/device/"
const clientStart = `{"client_id":"difyctl","device_label":"Laptop"}`

// spec: openapi-auth/relogin-replaces-the-previous-credential-of-the-device
// spec: openapi-auth/superseded-approval-is-not-handed-out
func TestDeviceHTTP(t *testing.T) {
	f := openTest(t)
	f.auth.Config.KnownDeviceClients = "difyctl"
	start := func() (string, string) {
		t.Helper()
		w := f.expect("POST", deviceRoot+"code", clientStart, nil, 200)
		v := payload(w)
		if !strings.HasPrefix(v["device_code"].(string), "dc_") || v["expires_in"] != float64(900) || v["interval"] != float64(5) || v["verification_uri"] != "https://studio.example.org/device" || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("device response")
		}
		return v["device_code"].(string), v["user_code"].(string)
	}
	poll := func(code, problem string) map[string]any {
		t.Helper()
		status := 400
		if problem == "" {
			status = 200
		}
		w := f.expect("POST", deviceRoot+"token", fmt.Sprintf(`{"client_id":"difyctl","device_code":%q}`, code), nil, status)
		v := payload(w)
		if problem != "" && (v["error"] != problem || len(v) != 1) || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("unexpected poll", problem, w.Code)
		}
		return v
	}
	mutate := func(action, code string, status int) *httptest.ResponseRecorder {
		t.Helper()
		return f.expect("POST", deviceRoot+action, fmt.Sprintf(`{"user_code":%q}`, code), f.jar, status)
	}
	if v := payload(f.expect("POST", deviceRoot+"code", `{"client_id":"unknown","device_label":"x"}`, nil, 400)); v["error"] != "unsupported_client" {
		t.Fatal(v)
	}
	for _, tc := range []struct{ method, path, body string }{
		{"GET", "lookup", ""}, {"POST", "code", "{"}, {"POST", "code", `{"client_id":"difyctl","device_label":null}`}, {"POST", "token", `{"device_code":"sensitive"}`},
	} {
		w := f.expect(tc.method, deviceRoot+tc.path, tc.body, nil, 400)
		if payload(w)["code"] != "bad_request" || strings.Contains(w.Body.String(), "sensitive") {
			t.Fatal(tc.path, "invalid input")
		}
	}
	code, user := start()
	verify := func(ok bool, client any) {
		t.Helper()
		v := payload(f.expect("GET", deviceRoot+"lookup?user_code="+strings.ToLower(user), "", nil, 200))
		if v["valid"] != ok || v["client_id"] != client || (v["expires_in_remaining"] == float64(900)) != ok {
			t.Fatal(v)
		}
	}
	verify(true, "difyctl")
	poll(code, "authorization_pending")
	poll(code, "slow_down")
	body := fmt.Sprintf(`{"user_code":%q}`, user)
	for _, op := range []string{"approve", "deny"} {
		f.rejectNonBrowser(deviceRoot+op, body)
		if w := f.send("POST", deviceRoot+op, body, f.jar, false); w.Code != 401 {
			t.Fatal("missing CSRF", w.Code)
		}
	}
	f.auth.Config.DisableBearer = true
	mutate("approve", user, 503)
	f.auth.Config.DisableBearer = false
	if payload(mutate("approve", user, 200))["status"] != "approved" {
		t.Fatal("approval")
	}
	if payload(mutate("deny", user, 409))["error"] != "already_resolved" {
		t.Fatal("denial after approval")
	}
	verify(false, "difyctl")
	f.redis.Del("isolated:device_code:" + code + ":last_poll")
	token := poll(code, "")
	if token["subject_type"] != "account" || token["account"].(map[string]any)["id"] != f.owner || token["default_workspace_id"] != f.tenant || token["subject_email"] != nil {
		t.Fatal("device account")
	}
	f.request("GET", "/workspaces", token["token"].(string), "", 200)
	verify(false, nil)
	f.redis.Del("isolated:device_code:" + code + ":last_poll")
	poll(code, "expired_token")
	code, user = start()
	if payload(mutate("deny", user, 200))["status"] != "denied" {
		t.Fatal("denial")
	}
	poll(code, "access_denied")
	if payload(mutate("deny", user, 404))["error"] != "expired_or_unknown" {
		t.Fatal("unknown")
	}
	first, a := start()
	second, b := start()
	mutate("approve", a, 200)
	mutate("approve", b, 200)
	f.request("GET", "/workspaces", token["token"].(string), "", 401)
	poll(first, "approval_superseded")
	fresh := poll(second, "")
	if fresh["token_id"] == token["token_id"] {
		t.Fatal("rotation reused token id")
	}
	f.request("GET", "/workspaces", fresh["token"].(string), "", 200)
	f.request("DELETE", "/account/sessions/self", fresh["token"].(string), "", 200)
	code, user = start()
	mutate("approve", user, 200)
	again := poll(code, "")
	if again["token_id"] == fresh["token_id"] || again["token_id"] == nil {
		t.Fatal("logout reused token id")
	}
	f.request("GET", "/workspaces", fresh["token"].(string), "", 401)
	f.request("GET", "/workspaces", again["token"].(string), "", 200)
	code, user = start()
	f.redis.FastForward(16 * time.Minute)
	verify(false, nil)
	poll(code, "expired_token")
}

func TestDeviceLimits(t *testing.T) {
	f := openTest(t)
	f.auth.Config.KnownDeviceClients = "difyctl"
	f.auth.Config.DeviceStartsPerIP = 1
	f.auth.Config.DeviceApprovalsPerSession = 1
	row := payload(f.expect("POST", deviceRoot+"code", clientStart, nil, 200))
	if v := payload(f.expect("POST", deviceRoot+"code", clientStart, nil, 429)); v["message"] != "rate_limited" {
		t.Fatal(v)
	}
	body := fmt.Sprintf(`{"user_code":%q}`, row["user_code"])
	f.expect("POST", deviceRoot+"deny", body, f.jar, 200)
	f.expect("POST", deviceRoot+"approve", body, f.jar, 429)
}
