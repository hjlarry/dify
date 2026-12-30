package adapter

import (
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/config"
)

func socialTest() *Social {
	return NewSocial(config.Console{ConsoleAPIURL: "https://api.example/", GitHubClientID: "github", GitHubClientSecret: "private", GoogleClientID: "google", GoogleClientSecret: "private"})
}

func TestSocialExchange(t *testing.T) {
	for _, tc := range []struct{ provider, auth, profile, emails, email string }{
		{"github", "token", `{"id":12345,"login":"user","name":"Alice","email":"alice@example.net"}`, "", "alice@example.net"},
		{"github", "token", `{"id":"12345","login":"user","email":null}`, `[{"email":"other@example.net","verified":true},{"email":"primary@example.net","primary":true}]`, "primary@example.net"},
		{"github", "token", `{"id":12345,"login":"user"}`, `[{"email":"private@example.net","verified":false,"primary":true},{"email":"ok@example.net","verified":true}]`, "ok@example.net"},
		{"github", "token", `{"id":12345,"login":"renamed"}`, `[{"email":"no@example.net","verified":false}]`, "12345@users.noreply.github.com"},
		{"github", "token", `{"id":12345,"login":"user"}`, "denied", "12345@users.noreply.github.com"},
		{"google", "Bearer", `{"sub":"12345","email":"user@example.net","name":"Name"}`, "", "user@example.net"},
	} {
		s := socialTest()
		address, err := s.AuthorizationURL(tc.provider, "challenge +/")
		u, e := url.Parse(address)
		if e != nil || err != nil || u.Scheme != "https" || u.Query().Get("state") != "challenge +/" || u.Query().Get("client_id") != tc.provider || strings.Contains(address, "private") {
			t.Fatal("invalid authorization URL", address, err)
		}
		redirect := "https://api.example/console/api/oauth/authorize/" + tc.provider
		if u.Query().Get("redirect_uri") != redirect {
			t.Fatal(address)
		}
		if tc.provider == "google" {
			if u.Host != "accounts.google.com" || u.Query().Get("scope") != "openid email" || u.Query().Get("response_type") != "code" {
				t.Fatal(address)
			}
		} else if u.Host != "github.com" || u.Query().Get("scope") != "user:email" {
			t.Fatal(address)
		}
		requests := 0
		s.http.Transport = challengeTransport(func(r *http.Request) (*http.Response, error) {
			requests++
			status, raw := 200, tc.profile
			if r.Method == "POST" {
				if err := r.ParseForm(); err != nil || r.Form.Get("client_id") != tc.provider || r.Form.Get("client_secret") != "private" || r.Form.Get("redirect_uri") != redirect || r.Form.Get("code") != "code +/" || r.Header.Get("Authorization") != "" || r.Header.Get("Accept") != "application/json" {
					t.Error("invalid code exchange")
				}
				if (tc.provider == "google") != (r.Form.Get("grant_type") == "authorization_code") {
					t.Error("grant type")
				}
				raw = `{"access_token":"personal"}`
			} else {
				if r.Header.Get("Authorization") != tc.auth+" personal" || r.URL.RawQuery != "" {
					t.Error("invalid profile authentication")
				}
				if r.URL.Path == "/user/emails" {
					raw = tc.emails
					if raw == "denied" {
						status = 403
					}
				}
			}
			return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(raw))}, nil
		})
		user, err := s.Identity(t.Context(), tc.provider, "code +/")
		if err != nil || user.ID != "12345" || user.Email != tc.email || (requests == 3) != (tc.emails != "") || tc.provider == "google" && user.Name != "" {
			t.Fatal(err, user, requests)
		}
	}
}

func TestSocialExchangeFailures(t *testing.T) {
	if _, err := NewSocial(config.Console{GoogleClientID: "only-id"}).AuthorizationURL("google", "state"); !errors.Is(err, domain.ErrSocialProvider) {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		reply  string
		status int
		want   error
	}{
		{`{"error":"sensitive"}`, 200, domain.ErrSocialDenied},
		{`{"access_token":"sensitive"}`, 400, domain.ErrSocialDenied},
		{`{"sub":"u","email":"hello@example.org","email_verified":false}`, 200, domain.ErrSocialDenied},
		{`{"sub":"sensitive"}`, 302, domain.ErrSocialRequest},
		{"", 0, domain.ErrSocialRequest},
	} {
		s := socialTest()
		s.http.Transport = challengeTransport(func(r *http.Request) (*http.Response, error) {
			if tc.status == 0 {
				return nil, errors.New("sensitive")
			}
			body := tc.reply
			status := tc.status
			if r.Method == "POST" && tc.status != 400 && !strings.Contains(body, "error") {
				body = `{"access_token":"fixture"}`
				status = 200
			}
			return &http.Response{StatusCode: status, Header: http.Header{"Location": {"https://other.example"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
		})
		if _, err := s.Identity(t.Context(), "google", "sensitive"); !errors.Is(err, tc.want) || strings.Contains(err.Error(), "sensitive") {
			t.Fatal(err)
		}
	}
}
