package httpserver

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNetworkAccessClientIP(t *testing.T) {
	r := httptest.NewRequest("GET", "/api/site", nil)
	r.RemoteAddr = "[::ffff:192.0.2.14]:9954"
	r.Header.Set("X-Forwarded-For", "192.0.2.33,198.51.100.22")
	for _, invalid := range []string{"", "192.0.2.0", "192.0.2.1/24", "bad,192.0.2.0/24", "::1%lo/128", "192.0.2.0/24,", strings.Repeat("192.0.2.0/24,", 256) + "::1/128"} {
		if got := ParseTrustedProxies(invalid).ClientIP(r); got != "" {
			t.Fatal(invalid, got)
		}
	}
	p := ParseTrustedProxies("::ffff:10.0.0.0/104, 2001:db8::/32")
	if got := p.ClientIP(r); got != "192.0.2.14" {
		t.Fatal("untrusted peer", got)
	}
	r.RemoteAddr = "[2001:db8::5]:443"
	r.Header.Add("X-Forwarded-For", "::ffff:10.1.0.2, 2001:db8::1")
	if got := p.ClientIP(r); got != "198.51.100.22" {
		t.Fatal(got)
	}
	for _, bad := range []string{"", "10.0.0.5", "invalid,192.0.2.20", "2001:db8::2%en0", "192.0.2.10:6700", "192.0.2.10,,10.0.1.3", strings.Repeat("10.1.0.1,", 32) + "192.0.2.20", strings.Repeat(" ", 2048) + "192.0.2.6"} {
		r.Header.Set("X-Forwarded-For", bad)
		if got := p.ClientIP(r); got != "" {
			t.Fatalf("untrusted chain %.32q: %s", bad, got)
		}
	}
}

func TestTrustedProxyHTTPS(t *testing.T) {
	p := ParseTrustedProxies("192.0.2.0/24")
	r := httptest.NewRequest("GET", "http://share.example/", nil)
	r.RemoteAddr = "198.51.100.22:4000"
	r.Header.Set("X-Forwarded-Proto", "https")
	if p.HTTPS(r) {
		t.Fatal("untrusted scheme")
	}
	r.RemoteAddr = "192.0.2.14:4000"
	if !p.HTTPS(r) {
		t.Fatal("TLS termination ignored")
	}
	r.Header.Add("X-Forwarded-Proto", "http")
	if p.HTTPS(r) {
		t.Fatal("ambiguous forwarded scheme")
	}
	if !p.HTTPS(httptest.NewRequest("GET", "https://share.example/", nil)) {
		t.Fatal("TLS ignored")
	}
}
