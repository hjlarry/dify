package transport

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/identity/usecase"
)

func TestSocialState(t *testing.T) {
	c := Console{Auth: &usecase.Console{}}
	c.Auth.Config.SecretKey = "test-only"
	c.Auth.Config.ConsoleWebURL = "https://studio.example"
	c.Auth.Config.ConsoleAPIURL = "https://api.example"
	now := time.Unix(1700000000, 0)
	state, nonce, err := c.newSocialState("github", "end_user", socialContext{Redirect: "/connections", Language: "zz", Zone: "Local"}, now)
	if err != nil || !strings.HasPrefix(state, socialPrefix) || !nonce.HttpOnly || !nonce.Secure || nonce.Path != "/" || nonce.SameSite != http.SameSiteLaxMode || nonce.MaxAge != 600 || len(nonce.Value) != 43 || nonce.Domain != "" {
		t.Fatal(err)
	}
	parallel, other, err := c.newSocialState("github", "console", socialContext{}, now)
	if err != nil || nonce.Name == other.Name {
		t.Fatal("parallel login nonce collision", err)
	}
	r := httptest.NewRequest("GET", "/", nil)
	for _, cookie := range []*http.Cookie{nil, {Name: nonce.Name, Value: "wrong"}, other} {
		bad := httptest.NewRequest("GET", "/", nil)
		if cookie != nil {
			bad.AddCookie(cookie)
		}
		if _, err := c.readSocialState(bad, "github", state, now); err == nil {
			t.Fatal("unbound state")
		}
	}
	r.AddCookie(nonce)
	r.AddCookie(other)
	for _, bad := range []string{state + "x", socialPrefix, "", "e30"} {
		if _, err := c.readSocialState(r, "github", bad, now); err == nil {
			t.Fatal("invalid state or downgrade")
		}
	}
	if _, err := c.readSocialState(r, "google", state, now); err == nil {
		t.Fatal("wrong provider accepted")
	}
	if _, err := c.readSocialState(r, "github", state, now.Add(601*time.Second)); err == nil {
		t.Fatal("expired")
	}
	parsed, err := c.readSocialState(r, "github", state, now.Add(600*time.Second))
	if err != nil || parsed.Context.Zone != "" || parsed.Context.Language != "" || parsed.Context.Redirect != "/connections" || parsed.Mode != "end_user" {
		t.Fatal(parsed, err)
	}
	w := httptest.NewRecorder()
	parsed.clear(w)
	if cookies := w.Result().Cookies(); len(cookies) != 1 || cookies[0].Name != nonce.Name || cookies[0].MaxAge != -1 {
		t.Fatal("wrong state cleared")
	}
	if s, err := c.readSocialState(r, "github", parallel, now); err != nil || s.Mode != "console" {
		t.Fatal(err)
	}
	legacy := base64.RawURLEncoding.EncodeToString([]byte(`{"mode":"end_user","invite_token":"invite","redirect_url":"/apps","timezone":"Asia/Tokyo"}`))
	s, err := c.readSocialState(r, "google", legacy, now)
	if err != nil || s.Mode != "console" || s.Context.Invite == nil || *s.Context.Invite != "invite" || s.Context.Zone != "Asia/Tokyo" {
		t.Fatal(err)
	}
	for _, garbage := range []string{"", "not-json", base64.URLEncoding.EncodeToString([]byte(`{"redirect_url":"/bad","invite_token":42}`))} {
		s, err := c.readSocialState(r, "google", garbage, now)
		if err != nil || s.Mode != "console" || *s.Context != (socialContext{}) {
			t.Fatal(err)
		}
	}
}

func TestSocialBrowserLanguage(t *testing.T) {
	for input, want := range map[string]string{
		"en-US,en;q=0.9": "en-US", "zh_Hant,zh-Hans;q=0.9": "zh-Hant", "pt": "pt-BR", "zh": "zh-Hans", "fr-FR,ja-JP": "fr-FR", "zh-Hans,en-US": "en-US", "ko;q=0.9,en-US;q=0.1": "en-US", "zh-CN": "", "en-US;q=0,*;q=0.7": "zh-Hans", "fr-FR;q=0": "", "bad;q=5": "", "ja;q=0.5,de;q=1": "de-DE",
	} {
		if got := browserLanguage(input); got != want {
			t.Errorf("Accept-Language %q got %q want %q", input, got, want)
		}
	}
}
