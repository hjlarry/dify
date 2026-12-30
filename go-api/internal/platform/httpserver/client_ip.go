package httpserver

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// TrustedProxies is only used to render optional network access metadata.
// Missing or invalid deployment configuration must not expose a proxy address.
type TrustedProxies []netip.Prefix

func ParseTrustedProxies(config string) TrustedProxies {
	entries := strings.Split(config, ",")
	if len(entries) > 256 {
		return nil
	}
	result := make(TrustedProxies, 0, len(entries))
	for _, entry := range entries {
		prefix, err := netip.ParsePrefix(strings.TrimSpace(entry))
		if err != nil || prefix != prefix.Masked() {
			return nil
		}
		if prefix.Addr().Is4In6() {
			if prefix.Bits() < 96 {
				return nil
			}
			prefix = netip.PrefixFrom(prefix.Addr().Unmap(), prefix.Bits()-96)
		}
		result = append(result, prefix)
	}
	return result
}

func (p TrustedProxies) contains(addr netip.Addr) bool {
	for _, prefix := range p {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

func address(value string) netip.Addr {
	addr, err := netip.ParseAddr(strings.TrimSpace(value))
	if err != nil || addr.Zone() != "" {
		return netip.Addr{}
	}
	return addr.Unmap()
}

// ClientIP checks the socket peer before consulting any forwarding headers.
// Validate every hop, even those to the left of the first untrusted proxy.
func (p TrustedProxies) ClientIP(r *http.Request) string {
	if len(p) == 0 {
		return ""
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	peer := address(host)
	if !peer.IsValid() {
		return ""
	}
	if !p.contains(peer) {
		return peer.String()
	}
	header := strings.Join(r.Header.Values("X-Forwarded-For"), ",")
	if len(header) > 2048 || strings.Count(header, ",") >= 32 {
		return ""
	}
	result := ""
	for value := range strings.SplitSeq(header, ",") {
		addr := address(value)
		if !addr.IsValid() {
			return ""
		}
		if !p.contains(addr) {
			result = addr.String()
		}
	}
	return result
}

// HTTPS uses the socket peer to decide whether a reverse proxy may report
// TLS termination. Multiple or chained protocol values are ambiguous.
func (p TrustedProxies) HTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	values := r.Header.Values("X-Forwarded-Proto")
	if len(values) != 1 || !strings.EqualFold(values[0], "https") {
		return false
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	return p.contains(address(host))
}
