package outbound

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"testing"
	"time"
)

func TestPublicDialer(t *testing.T) {
	for _, s := range []string{"127.0.0.1", "::1", "10.1.1.1", "172.16.2.3", "192.168.1.1", "::ffff:127.0.0.1", "169.254.169.254", "fe80::1", "fd00::1", "100.100.100.200", "168.63.129.16", "64:ff9b::a00:1", "0.0.0.0", "::", "224.0.0.1"} {
		if public(netip.MustParseAddr(s)) {
			t.Fatal(s)
		}
	}
	addrs := []netip.Addr{netip.MustParseAddr("93.184.216.34"), netip.MustParseAddr("2606:4700:4700::1111")}
	lookups, calls := 0, 0
	d := dialer{func(ctx context.Context, network, host string) ([]netip.Addr, error) {
		if host != "example.org" {
			t.Fatal(host)
		}
		lookups++
		return addrs, nil
	}, func(ctx context.Context, network, addr string) (net.Conn, error) {
		calls++
		if addr != "93.184.216.34:443" {
			t.Fatalf("unexpected address %s", addr)
		}
		a, b := net.Pipe()
		_ = b.Close()
		return a, nil
	}}
	conn, err := d.dial(t.Context(), "tcp", "example.org:443")
	if err != nil || calls != 1 || lookups != 1 {
		t.Fatal(err, calls, lookups)
	}
	_ = conn.Close()
	addrs = append(addrs, netip.MustParseAddr("10.0.0.1"))
	if _, err := d.dial(t.Context(), "tcp", "example.org:443"); !errors.Is(err, ErrDestination) || calls != 1 {
		t.Fatal(err, calls)
	}
}

func TestPublicRedirects(t *testing.T) {
	c := NewClient(time.Second)
	defer c.CloseIdleConnections()
	for _, raw := range []string{"http://127.0.0.1:6543", "http://[::1]", "https://169.254.169.254", "https://user:pass@example.org", "file:///tmp/dsl"} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, raw, nil)
		if err != nil {
			t.Fatal(err)
		}
		if resp, err := c.Do(req); !errors.Is(err, ErrDestination) {
			if resp != nil {
				_ = resp.Body.Close()
			}
			t.Fatalf("restricted URL not blocked: %v", err)
		}
	}
	a, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://first.example/path", nil)
	b, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://second.example/other", nil)
	b.Header.Set("Authorization", "Bearer test")
	b.Header.Set("X-Token", "test")
	if c.CheckRedirect(b, []*http.Request{a}) != nil || len(b.Header) != 0 {
		t.Fatal("cross-origin headers retained")
	}
	b.URL.Scheme = "http"
	if c.CheckRedirect(b, []*http.Request{a}) == nil {
		t.Fatal("TLS downgrade allowed")
	}
}
func TestRedirectChainAndTimeouts(t *testing.T) {
	a, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://initial.example/one", nil)
	b, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://public.example/two", nil)
	c, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://public.example/three", nil)
	c.Header.Set("X-Api-Key", "private")
	if err := redirect(c, []*http.Request{a, b}); err != nil || c.Header.Get("X-Api-Key") != "" {
		t.Fatal("restored private header", err)
	}
	x, y := net.Pipe()
	defer func() { _ = x.Close() }()
	defer func() { _ = y.Close() }()
	conn := timedConn{Conn: x, read: 10 * time.Millisecond, write: 10 * time.Millisecond}
	for _, op := range []func([]byte) (int, error){conn.Read, conn.Write} {
		_, err := op([]byte{1})
		var e net.Error
		if !errors.As(err, &e) || !e.Timeout() {
			t.Fatal(err)
		}
	}
}
