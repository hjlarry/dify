// Package outbound provides the restricted client for URLs chosen by users.
// Trusted service endpoints (for example, the plugin daemon) use separate clients.
package outbound

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

var ErrDestination = errors.New("destination is not a public HTTP endpoint")

// Special networks which are still global unicast according to netip. This
// includes translation/tunnelling prefixes and platform virtual addresses.
var reserved = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("168.63.129.16/32"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("3fff::/20"),
}

func public(ip netip.Addr) bool {
	if ip.Zone() != "" {
		return false
	}
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
		return false
	}
	if ip.Is6() && ip.As16()[0]&0xe0 != 0x20 {
		return false
	}
	for _, r := range reserved {
		if r.Contains(ip) {
			return false
		}
	}
	return true
}

type dialer struct {
	lookup  func(context.Context, string, string) ([]netip.Addr, error)
	connect func(context.Context, string, string) (net.Conn, error)
}

// Resolve exactly once for each connection and pass only numeric addresses to
// the socket dialer. TLS SNI and the HTTP host still use the request hostname.
func (d dialer) dial(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil || host == "" || strings.Contains(host, "%") {
		return nil, ErrDestination
	}
	ips, err := d.lookup(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	if len(ips) == 0 {
		return nil, ErrDestination
	}
	for _, ip := range ips {
		if !public(ip) {
			return nil, ErrDestination
		}
	}
	for _, ip := range ips {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		conn, e := d.connect(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
		if e == nil {
			return conn, nil
		}
		err = e
	}
	return nil, err
}

type transport struct{ *http.Transport }

func allowed(u *url.URL) bool {
	return u != nil && (u.Scheme == "https" || u.Scheme == "http") && u.Hostname() != "" && u.User == nil && u.Opaque == "" && !strings.Contains(u.Hostname(), "%")
}

func (t transport) RoundTrip(r *http.Request) (*http.Response, error) {
	if !allowed(r.URL) {
		return nil, ErrDestination
	}
	return t.Transport.RoundTrip(r)
}

func redirect(next *http.Request, via []*http.Request) error {
	if !allowed(next.URL) || len(via) >= 10 {
		return ErrDestination
	}
	if len(via) == 0 {
		return ErrDestination
	}
	from := via[len(via)-1].URL
	if from.Scheme == "https" && next.URL.Scheme != "https" {
		return ErrDestination
	}
	// net/http may copy headers from the initial request again on a later
	// redirect. Once a chain leaves the origin, never restore its secrets.
	crossed := false
	for _, earlier := range via {
		if !strings.EqualFold(earlier.URL.Host, next.URL.Host) || earlier.URL.Scheme != next.URL.Scheme {
			crossed = true
			break
		}
	}
	if crossed {
		if next.Body != nil && next.Body != http.NoBody {
			return ErrDestination
		}
		// Do not forward caller-provided secrets (including custom API key headers).
		next.Header = make(http.Header)
	}
	next.Header.Del("Referer")
	return nil
}

func NewClient(timeout time.Duration) *http.Client {
	return NewRequestClient(Timeouts{Total: timeout})
}

// Timeouts applies independent limits to dialing and each blocking socket
// operation. Total covers the entire exchange, including redirects.
type Timeouts struct{ Total, Connect, Read, Write time.Duration }

type timedConn struct {
	net.Conn
	read, write time.Duration
}

func (c timedConn) Read(b []byte) (int, error) {
	if c.read > 0 {
		if err := c.SetReadDeadline(time.Now().Add(c.read)); err != nil {
			return 0, err
		}
	}
	return c.Conn.Read(b)
}
func (c timedConn) Write(b []byte) (int, error) {
	if c.write > 0 {
		if err := c.SetWriteDeadline(time.Now().Add(c.write)); err != nil {
			return 0, err
		}
	}
	return c.Conn.Write(b)
}

func NewRequestClient(t Timeouts) *http.Client {
	if t.Connect <= 0 {
		t.Connect = 10 * time.Second
	}
	d := dialer{net.DefaultResolver.LookupNetIP, (&net.Dialer{Timeout: t.Connect, KeepAlive: 30 * time.Second}).DialContext}
	connect := func(ctx context.Context, network, addr string) (net.Conn, error) {
		attempt, stop := context.WithTimeout(ctx, t.Connect)
		defer stop()
		conn, err := d.dial(attempt, network, addr)
		if err != nil || t.Read <= 0 && t.Write <= 0 {
			return conn, err
		}
		return timedConn{Conn: conn, read: t.Read, write: t.Write}, nil
	}
	return &http.Client{Timeout: t.Total, CheckRedirect: redirect, Transport: transport{&http.Transport{
		DialContext: connect, TLSHandshakeTimeout: t.Connect, ResponseHeaderTimeout: t.Read, ExpectContinueTimeout: time.Second,
		IdleConnTimeout: 45 * time.Second, MaxIdleConns: 64, MaxResponseHeaderBytes: 1 << 20,
	}}}
}
