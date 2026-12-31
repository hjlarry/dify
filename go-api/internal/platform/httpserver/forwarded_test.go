package httpserver

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestForwardedHeaders(t *testing.T) {
	// Compare the single-hop cases with Dify 1.21.1 Werkzeug ProxyFix.
	for _, tc := range []struct {
		name, host, proto, port, origin string
	}{
		{"port", "api.test:5001", "https", "8443", "https://api.test:8443"},
		{"tls", "api.test:5001", "https", "443", "https://api.test"},
		{"clear text", "api.test", "http", "80", "http://api.test"},
		{"v6", "[2001:db8::1]", "https", "4443", "https://[2001:db8::1]:4443"},
		{"v6 default", "[2001:db8::1]:5001", "https", "443", "https://[2001:db8::1]"},
		{"chain", "api.test:5001", "http, https", "9080", "https://api.test:9080"},
		{"invalid", "api.test:5001", "bad", "123456", "http://api.test:5001"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", "/", nil)
			req.Host = tc.host
			req.RemoteAddr = "192.0.2.32:1234"
			req.Header.Add("X-Forwarded-For", "198.51.100.1")
			req.Header.Add("X-Forwarded-For", "192.0.2.1, 203.0.113.2")
			req.Header.Set("X-Forwarded-Host", "ignored.test")
			req.Header.Set("X-Forwarded-Proto", tc.proto)
			req.Header.Set("X-Forwarded-Port", tc.port)
			for _, enabled := range []bool{true, false} {
				h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					expected, ip := tc.origin, "203.0.113.2"
					if !enabled {
						expected, ip = "http://"+tc.host, "192.0.2.32"
					}
					if got := RemoteIP(r); got != ip {
						t.Errorf("client %s, want %s", got, ip)
					}
					if got := TransferBase(w, r); got != expected+"/openapi/v1/transfers/" {
						t.Errorf("transfer URL %s", got)
					}
					if r.RemoteAddr != req.RemoteAddr || r.TLS != nil || ParseTrustedProxies("198.51.100.0/24").ClientIP(r) != "192.0.2.32" {
						t.Fatal("lost the original peer")
					}
				})
				ForwardedHeaders(h, enabled).ServeHTTP(httptest.NewRecorder(), req)
				if req.Host != tc.host {
					t.Fatal("mutated incoming host")
				}
			}
		})
	}
}

func TestForwardedHeaderFallback(t *testing.T) {
	req := httptest.NewRequest("GET", "https://dify.test/", nil)
	req.RemoteAddr = "[2001:db8::1]:3010"
	req.Header.Set("X-Forwarded-For", "198.51.100.3, unknown")
	req.Header.Set("X-Forwarded-Proto", "http")
	ForwardedHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := RemoteIP(r); got != "2001:db8::1" || RequestOrigin(r) != "https://dify.test" {
			t.Fatal(got, RequestOrigin(r))
		}
	}), true).ServeHTTP(httptest.NewRecorder(), req)
}
