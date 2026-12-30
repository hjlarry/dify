package transport

import (
	"strings"
	"testing"
)

func TestSocialLoginRedirects(t *testing.T) {
	const base = "https://studio.example/ui"
	const web = "https://apps.example/portal"
	sites := loginSites{console: base, web: web}
	for _, bad := range []string{"//example.org", "https://studio.example.evil/ui", "https://studio.example:8443/ui", "http://studio.example/ui", "https://user@studio.example/ui", "/a\\b", "/a%255Cb", "/%25/%252e%252e/file", "/ui/%2E%2e", "/%252foutside", "/bad path", "/ok?bad\r\n", "/%00foo", "app", "javascript:void(0)"} {
		if got := sites.consoleTarget(bad); got != base {
			t.Errorf("console %q => %q", bad, got)
		}
	}
	for in, expected := range map[string]string{
		"/app?a=1&a=2#run":                 base + "/app?a=1&a=2#run",
		"/ui/app":                          base + "/app",
		"https://STUDIO.example:443/other": "https://studio.example/other",
	} {
		if got := sites.consoleTarget(in); got != expected {
			t.Errorf("%q => %q", in, got)
		}
	}
	for in, expected := range map[string]string{
		"":                     web + "/my-apps",
		"/connections/c%2Fd":   web + "/connections/c%2Fd",
		"/connections/abc/def": web + "/my-apps",
		"/chat/x":              web + "/my-apps",
		base + "/my-apps":      base + "/my-apps",
		"/signin/x":            web + "/my-apps",
	} {
		if dest, personal := sites.endUserTarget(in); dest != expected || !personal {
			t.Error(in, dest, personal)
		}
	}
	challenge := strings.Repeat("A", 43)
	expected := base + "/signin?is_end_user=1&redirect_url=%2Fconnections%2Fx%3Fv%3D1%23a&code_challenge=" + challenge
	target := sites.pkceTarget(web+"/connections/x?v=1#a", challenge)
	if target != expected {
		t.Fatal(target)
	}
	if dest, personal := sites.endUserTarget(target); dest != target || personal {
		t.Fatal(dest, personal)
	}
	if sites.pkceTarget(base+"/connections", challenge) != "" || sites.pkceTarget("/my-apps", "bad") != "" || sites.pkceTarget("/signin", challenge) != "" {
		t.Fatal("invalid PKCE context accepted")
	}
	for in, want := range map[string]string{"/a?#b": "/a?message=try+again#b", "/a?i=1?#b": "/a?i=1?&message=try+again#b", "/a#?q": "/a?message=try+again#?q"} {
		if got := addLoginQuery(in, "message", "try again"); got != want {
			t.Error(in, got)
		}
	}
}
