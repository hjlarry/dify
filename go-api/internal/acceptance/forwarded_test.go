package acceptance_test

import (
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestForwardedConsoleOrigin(t *testing.T) {
	pg := pgtest.Empty(t)
	d := isolated(t, pg, modelDaemon(t))
	d.run("migrate", "-mode", "install")
	d.env = append(d.env, "SERVICE_API_URL=", "RESPECT_XFORWARD_HEADERS_ENABLED=true")
	d.start("api")
	upstream, err := url.Parse(d.URL)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httptest.NewServer(&httputil.ReverseProxy{Rewrite: func(p *httputil.ProxyRequest) {
		p.SetURL(upstream)
		p.Out.Host = "dify.example.test:5001"
		p.Out.Header.Set("X-Forwarded-For", "203.0.113.24")
		p.Out.Header.Set("X-Forwarded-Proto", "https")
		p.Out.Header.Set("X-Forwarded-Port", "8443")
	}})
	defer proxy.Close()
	d.URL = proxy.URL
	d.Login()
	var ip string
	if err := pg.QueryRow(t.Context(), "select last_login_ip from accounts where id=$1", d.Account).Scan(&ip); err != nil || ip != "203.0.113.24" {
		t.Fatalf("forwarded login IP %q, %v", ip, err)
	}
	if got := d.JSON("GET", "datasets/api-base-info", nil, 200)["api_base_url"]; got != "https://dify.example.test:8443/v1" {
		t.Fatalf("unexpected public API origin %v", got)
	}
}
