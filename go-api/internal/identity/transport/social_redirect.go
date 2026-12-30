package transport

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

type loginSites struct{ console, web string }

func (c Console) loginSites() loginSites {
	cfg := c.Auth.Config
	web := cfg.AppWebURL
	if web == "" {
		web = cfg.ConsoleWebURL
	}
	return loginSites{console: cfg.ConsoleWebURL, web: web}
}

var encodedLoginByte = regexp.MustCompile(`%[0-9a-fA-F]{2}`)
var portalRoute = regexp.MustCompile(`^/(?:my-apps|connections(?:/(?:[A-Za-z0-9._~-]|%[0-9A-Fa-f]{2})+)?)$`)
var challengeS256 = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

func loginPort(u *url.URL) int {
	if u.Port() != "" {
		port, err := strconv.Atoi(u.Port())
		if err != nil || port > 65535 {
			return -1
		}
		return port
	}
	if u.Scheme == "https" {
		return 443
	}
	return 80
}

func unsafeLoginPath(path string) bool {
	for i := range 3 {
		if !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") || strings.ContainsFunc(path, func(r rune) bool { return r < 32 || r == 127 || r == '\\' }) {
			return true
		}
		for _, segment := range strings.Split(path, "/") {
			if segment == "." || segment == ".." {
				return true
			}
		}
		if i == 2 || !strings.Contains(path, "%") {
			break
		}
		// An escaped literal percent must not mask a later encoded path segment.
		path = encodedLoginByte.ReplaceAllStringFunc(path, func(s string) string {
			b, _ := strconv.ParseUint(s[1:], 16, 8)
			return string([]byte{byte(b)})
		})
	}
	return false
}

// Only deployment configuration can supply an origin. Keep the raw path,
// query and fragment for navigation after checking decoded path boundaries.
func loginRedirect(target, frontend string) (destination, route string) {
	if target == "" || strings.HasPrefix(target, "//") || strings.ContainsFunc(target, func(r rune) bool { return r <= 32 || r == 127 || r == '\\' }) {
		return "", ""
	}
	base, err := url.Parse(frontend)
	if err != nil {
		return "", ""
	}
	origin := ""
	if base.Scheme != "" || base.Host != "" {
		if (base.Scheme != "http" && base.Scheme != "https") || base.Hostname() == "" || base.User != nil || loginPort(base) < 0 {
			return "", ""
		}
		origin = base.Scheme + "://" + base.Host
	}
	prefix := strings.TrimRight(base.EscapedPath(), "/")
	if prefix != "" && unsafeLoginPath(prefix) {
		return "", ""
	}
	raw, suffix := loginPath(target)
	u, err := url.Parse(raw)
	if err != nil {
		return "", ""
	}
	path := u.EscapedPath()
	absolute := u.Scheme != "" || u.Host != ""
	if absolute {
		if origin == "" || u.User != nil || base.Scheme != u.Scheme || !strings.EqualFold(base.Hostname(), u.Hostname()) || loginPort(base) != loginPort(u) {
			return "", ""
		}
		if path == "" {
			path = "/"
		}
	}
	if unsafeLoginPath(path) {
		return "", ""
	}
	switch {
	case path == prefix:
		route = "/"
	case strings.HasPrefix(path, prefix+"/"):
		route = strings.TrimPrefix(path, prefix)
	case !absolute:
		route = path
		path = prefix + path
	}
	return origin + path + suffix, route
}

func loginPath(target string) (string, string) {
	if i := strings.IndexAny(target, "?#"); i >= 0 {
		return target[:i], target[i:]
	}
	return target, ""
}

func (s loginSites) consoleTarget(target string) string {
	if dest, _ := loginRedirect(target, s.console); dest != "" {
		return dest
	}
	if s.console != "" {
		return s.console
	}
	return "/"
}

func (s loginSites) signin(params string) string {
	return strings.TrimRight(s.console, "/") + "/signin?" + params
}

func addLoginQuery(target, key, value string) string {
	raw, fragment, hasFragment := strings.Cut(target, "#")
	separator := "?"
	if before, query, ok := strings.Cut(raw, "?"); ok {
		if query == "" {
			raw = before
		} else {
			separator = "&"
		}
	}
	raw += separator + key + "=" + url.QueryEscape(value)
	if hasFragment {
		raw += "#" + fragment
	}
	return raw
}

func portalLogin(target, base string) (string, string) {
	if target == "" {
		target = strings.TrimRight(base, "/") + "/my-apps"
	}
	dest, route := loginRedirect(target, base)
	if !portalRoute.MatchString(route) {
		return "", ""
	}
	_, suffix := loginPath(dest)
	return dest, route + suffix
}

// A PKCE handoff always resumes on Console sign-in. The verifier never
// leaves the Web tab. Only direct personal portal returns need a Web cookie.
func (s loginSites) pkceTarget(target, challenge string) string {
	_, route := portalLogin(target, s.web)
	if route == "" || !challengeS256.MatchString(challenge) {
		return ""
	}
	return s.signin("is_end_user=1&redirect_url=" + url.QueryEscape(route) + "&code_challenge=" + challenge)
}

func (s loginSites) endUserTarget(target string) (destination string, personal bool) {
	if dest, route := loginRedirect(target, s.console); route == "/signin" {
		return dest, false
	}
	if dest, _ := portalLogin(target, s.web); dest != "" {
		return dest, true
	}
	if target != "" && !strings.HasPrefix(target, "/") && s.web != s.console {
		if dest, _ := portalLogin(target, s.console); dest != "" {
			return dest, true
		}
	}
	if dest, _ := portalLogin("", s.web); dest != "" {
		return dest, true
	}
	return "/my-apps", false
}
