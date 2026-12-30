package transport_test

import (
	"context"
	"errors"
	"net/url"
	"testing"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/config"
)

func TestReleasePublicConsole(t *testing.T) {
	f := fixture(t)
	if v := payload(f.expect("GET", "/console/api/ping", "", nil, 200)); len(v) != 1 || v["result"] != "pong" {
		t.Fatal(v)
	}
	const path = "/console/api/version"
	body := payload(f.expect("GET", path, "", nil, 422))
	detail, ok := body["error"].(map[string]any)
	if !ok || detail["type"] != "validation_error" || detail["details"] != "Validation error for parameter 'query'" || detail["message"] != detail["details"] || detail["status"] != float64(422) {
		t.Fatal(body)
	}
	t.Setenv("CHECK_UPDATE_URL", "")
	if config.LoadFromEnv().CheckUpdateURL != "" {
		t.Fatal("empty URL must disable release checks")
	}
	check := func(current, want, notes string) {
		t.Helper()
		v := payload(f.expect("GET", path+"?current_version="+url.QueryEscape(current), "", nil, 200))
		if len(v) != 2 || v["version"] != want || v["release_notes"] != notes {
			t.Fatal(current, v)
		}
	}
	check("1.0", "1.21.1", "")
	for _, tc := range [][3]string{
		{"1", "1.0", ""}, {"1.1", "1.0", ""}, {"1.0-beta", "1.0-rc1", "news"},
		{"v1.0a1.dev2", "1.0a1", "news"}, {"1.0.dev1", "1.0-alpha", "news"},
		{"1", "1.post1", "news"}, {"1.0+abc.2", "1.0+abc.10", "news"},
		{"1.1.2", "1!0.1", "news"}, {"bad", "2", ""}, {"1", "not.version", ""},
	} {
		f.auth.LookupRelease = func(_ context.Context, v string) (domain.Release, error) {
			if v != tc[0] {
				t.Fatal(v)
			}
			return domain.Release{Version: tc[1], Notes: "news"}, nil
		}
		want := domain.InstalledVersion
		if tc[2] != "" {
			want = tc[1]
		}
		check(tc[0], want, tc[2])
	}
	f.auth.LookupRelease = func(context.Context, string) (domain.Release, error) {
		return domain.Release{}, errors.New("private upstream detail")
	}
	check("1.0", "1.0", "")
}
