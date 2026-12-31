package httpserver

import (
	"context"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

type forwardedKey struct{}
type forwardedRequest struct {
	ip    string
	https bool
}

// ForwardedHeaders matches the 1.21.1 single-proxy deployment. The ingress must
// overwrite forwarded headers. Keep the socket peer and TLS state intact for
// the separate network-access CIDR policy.
func ForwardedHeaders(next http.Handler, enabled bool) http.Handler {
	if !enabled {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f := forwardedRequest{https: strings.EqualFold(lastHop(r.Header, "X-Forwarded-Proto"), "https")}
		if ip := address(lastHop(r.Header, "X-Forwarded-For")); ip.IsValid() {
			f.ip = ip.String()
		}
		r = r.WithContext(context.WithValue(r.Context(), forwardedKey{}, f))
		if port, err := strconv.ParseUint(lastHop(r.Header, "X-Forwarded-Port"), 10, 16); err == nil && port != 0 {
			authority := url.URL{Host: r.Host}
			if host := authority.Hostname(); host != "" {
				r.Host = net.JoinHostPort(host, strconv.Itoa(int(port)))
				if (port == 443 && isHTTPS(r)) || (port == 80 && !isHTTPS(r)) {
					r.Host = host
					if strings.Contains(host, ":") {
						r.Host = "[" + host + "]"
					}
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

func lastHop(headers http.Header, name string) string {
	values := headers.Values(name)
	if len(values) == 0 {
		return ""
	}
	raw := values[len(values)-1]
	return strings.TrimSpace(raw[strings.LastIndexByte(raw, ',')+1:])
}

func isHTTPS(r *http.Request) bool {
	f, _ := r.Context().Value(forwardedKey{}).(forwardedRequest)
	return r.TLS != nil || f.https
}

func RequestOrigin(r *http.Request) string {
	if isHTTPS(r) {
		return "https://" + r.Host
	}
	return "http://" + r.Host
}

// RemoteIP supplies the login audit and rate-limit address.
func RemoteIP(r *http.Request) string {
	f, _ := r.Context().Value(forwardedKey{}).(forwardedRequest)
	if f.ip != "" {
		return f.ip
	}
	addr, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return addr
}
