package acceptance_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestEnterpriseLicenseAdmission(t *testing.T) {
	d := isolated(t, pgtest.Open(t), modelDaemon(t))
	var calls atomic.Int32
	var reply atomic.Value
	reply.Store(`{"License":{"status":"expired"}}`)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/inner/api/info" || r.Header.Get("Enterprise-Api-Secret-Key") != "local" {
			t.Error("unexpected license request", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		calls.Add(1)
		raw := reply.Load().(string)
		if raw == "" {
			http.Error(w, "enterprise offline", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(raw))
	}))
	t.Cleanup(upstream.Close)
	d.env = append(d.env, "DEPLOYMENT_EDITION=ENTERPRISE", "ENTERPRISE_API_URL="+upstream.URL, "ENTERPRISE_API_SECRET_KEY=local", "REDIS_KEY_PREFIX=restricted", "WEB_API_CORS_ALLOW_ORIGINS="+d.URL, "OPENAPI_CORS_ALLOW_ORIGINS="+d.URL)
	d.start("api")
	const key = "restricted:enterprise:license:status"
	const unknown = "Unable to verify enterprise license. Please contact your administrator."
	preflight := map[string]string{"Origin": d.URL, "Access-Control-Request-Method": "POST"}
	for _, path := range []string{
		"/console/api/system-features", "/console/api/setup", "/console/api/init", "/console/api/login",
		"/console/api/features", "/console/api/account/profile", "/console/api/workspaces/current/model-providers",
		"/console/api/version", "/console/api/activate/check", "/api/system-features", "/files/test", "/openapi/v1/test",
	} {
		d.service("", "OPTIONS", path, nil, 204, preflight)
	}
	d.service("", "GET", "/health", nil, 200)
	d.service("", "GET", "/inner/api/no-such-command", nil, 404)
	if calls.Load() != 0 {
		t.Fatal("license recovery requires a working enterprise server")
	}
	check := func(method, path string, want int, code, message string, headers ...map[string]string) {
		t.Helper()
		data, h := d.service("", method, path, nil, want, headers...)
		var body object
		if json.Unmarshal(data, &body) != nil || body["code"] != code || body["message"] != message || body["status"] != float64(want) {
			t.Fatalf("%s response %s", path, data)
		}
		cookies := (&http.Response{Header: h}).Cookies()
		if want != 401 {
			if len(cookies) != 0 {
				t.Fatal(path, "unexpected logout")
			}
			return
		}
		expected := map[string]bool{"access_token": true, "csrf_token": true, "refresh_token": true}
		for _, cookie := range cookies {
			if !expected[cookie.Name] || cookie.Value != "" || !cookie.Expires.Equal(time.Unix(0, 0)) {
				t.Fatalf("%s unexpected cookie %s", path, cookie.Name)
			}
			delete(expected, cookie.Name)
		}
		if len(expected) > 0 || h.Get("WWW-Authenticate") != `Bearer realm="api"` {
			t.Fatal(path, "missing logout headers", expected)
		}
	}
	for _, path := range []string{"/console/api/apps", "/api/messages"} {
		check("GET", path, 401, "unauthorized_and_force_logout", "Enterprise license is expired. Please contact your administrator.")
	}
	for _, path := range []string{"/v1", "/v1/chat-messages", "/mcp", "/mcp/server"} {
		check("POST", path, 403, "forbidden", "license_required")
	}
	check("POST", "/triggers/webhook/hook", 503, "service_unavailable", "license_required")
	check("OPTIONS", "/v1/chat-messages", 403, "forbidden", "license_required", preflight)
	if calls.Load() != 1 || d.cache.TTL(key) != 30*time.Second {
		t.Fatal("expired cache", calls.Load(), d.cache.TTL(key))
	}
	for _, status := range []string{"active", "expiring", "none"} {
		d.cache.FastForward(d.cache.TTL(key))
		reply.Store(`{"License":{"status":"` + status + `"}}`)
		d.service("", "OPTIONS", "/v1/chat-messages", nil, 204, preflight)
		d.service("", "OPTIONS", "/triggers/webhook/hook", nil, 204, preflight)
		ttl := 10 * time.Minute
		if status == "none" {
			ttl = 30 * time.Second
		}
		if value, err := d.cache.Get(key); err != nil || value != status || d.cache.TTL(key) != ttl {
			t.Fatal(status, value, err, d.cache.TTL(key))
		}
	}
	for _, record := range []struct{ raw, status string }{
		{`{"License":{"expiredAt":"today"}}`, "inactive"},
		{`{"License":{"status":"lost"}}`, "lost"},
	} {
		if err := d.cache.Set(key, "invalid"); err != nil {
			t.Error(err)
		}
		reply.Store(record.raw)
		check("GET", "/console/api/apps", 401, "unauthorized_and_force_logout", "Enterprise license is "+record.status+". Please contact your administrator.")
		if d.cache.TTL(key) != 30*time.Second {
			t.Fatal("invalid cache", record.status)
		}
	}
	d.cache.Del(key)
	for _, raw := range []string{"", `{}`, `{"License":{}}`, `{"License":{"status":null}}`, `{"License":{"status":"other"}}`} {
		reply.Store(raw)
		check("GET", "/api/messages", 401, "unauthorized_and_force_logout", unknown)
		check("GET", "/v1/apps", 403, "forbidden", "license_required")
		check("POST", "/triggers/webhook/hook", 503, "service_unavailable", "license_required")
		if d.cache.Exists(key) {
			t.Fatal("cached unavailable license", raw)
		}
	}
	d.cache.SetError("ERR cache offline")
	reply.Store(`{"License":{"status":"active"}}`)
	d.service("", "OPTIONS", "/v1/chat-messages", nil, 204, preflight)
	reply.Store(`{"License":{"status":"inactive"}}`)
	check("POST", "/v1/chat-messages", 403, "forbidden", "license_required")
	d.cache.SetError("")
}
