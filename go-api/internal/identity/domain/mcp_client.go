package domain

import (
	"context"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type ClientMetadataFetcher func(context.Context, string) ([]byte, error)

const ClientMetadataLimit = 5 << 10

type MCPClient struct {
	ID, ClientID, Kind, Name string
	Redirects                []string
	IssuedAt, FetchedAt      time.Time
}

func MCPDisplayName(raw any, fallback string) string {
	s, _ := raw.(string)
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < 32 || r == 127 {
			return -1
		}
		return r
	}, s))
	if s == "" {
		s = fallback
	}
	if utf8.RuneCountInString(s) > 120 {
		return string([]rune(s)[:120])
	}
	return s
}

func MCPLoopbackURL(u *url.URL) bool {
	if u.Scheme != "http" {
		return false
	}
	switch strings.ToLower(u.Hostname()) {
	case "127.0.0.1", "localhost", "::1":
		return true
	default:
		return false
	}
}

func MCPRedirect(raw string) bool {
	if raw == "" || utf8.RuneCountInString(raw) > 2048 || strings.ContainsAny(raw, "\\\r\n\t") {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Fragment != "" || u.Hostname() == "" || u.Scheme != "https" && !MCPLoopbackURL(u) {
		return false
	}
	if p := u.Port(); p != "" {
		if _, err := strconv.ParseUint(p, 10, 16); err != nil {
			return false
		}
	}
	return true
}

func MCPRedirects(raw any) []string {
	uris, _ := raw.([]any)
	redirects := make([]string, 0, len(uris))
	for _, value := range uris {
		uri, _ := value.(string)
		if !MCPRedirect(uri) {
			return nil
		}
		redirects = append(redirects, uri)
	}
	return redirects
}

func metadataHost(clientID string) string {
	if !strings.HasPrefix(clientID, "https://") || !MCPRedirect(clientID) {
		return ""
	}
	u, _ := url.Parse(clientID)
	if len(u.EscapedPath()) <= 1 {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

func ClientMetadataHost(clientID, configured string) (string, bool) {
	host := metadataHost(clientID)
	if host == "" {
		return "", false
	}
	restricted := false
	for _, entry := range strings.Split(configured, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		if strings.EqualFold(host, entry) {
			return host, true
		}
		restricted = true
	}
	return host, !restricted
}

// Only a native loopback callback may choose an ephemeral port.
func (c MCPClient) AllowsRedirect(requested string) bool {
	if !MCPRedirect(requested) {
		return false
	}
	target, _ := url.Parse(requested)
	for _, redirect := range c.Redirects {
		if requested == redirect {
			return true
		}
		if !MCPLoopbackURL(target) {
			continue
		}
		registered, err := url.Parse(redirect)
		if err == nil && MCPLoopbackURL(registered) && strings.EqualFold(registered.Hostname(), target.Hostname()) && registered.EscapedPath() == target.EscapedPath() && registered.RawQuery == target.RawQuery {
			return true
		}
	}
	return false
}
