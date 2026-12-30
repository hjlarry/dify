package domain

import (
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const ClientMetadataLimit = 5 << 10

type MCPClient struct {
	ID, ClientID, Kind, Name string
	Redirects                []string
	IssuedAt                 time.Time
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

func loopbackURL(u *url.URL) bool {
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
	if err != nil || u.User != nil || u.Fragment != "" || u.Hostname() == "" || u.Scheme != "https" && !loopbackURL(u) {
		return false
	}
	if p := u.Port(); p != "" {
		if _, err := strconv.ParseUint(p, 10, 16); err != nil {
			return false
		}
	}
	return true
}
