package transport_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

const loginCodePath = "/console/api/email-code-login"

func loginCodeFixture(t *testing.T) *consoleFixture {
	f := mailFixture(t)
	f.auth.Config.CodeLogin = true
	f.auth.Config.LoginCodeTTL = 5 * time.Minute
	f.auth.Config.LoginCodeAttempts = 5
	return f
}

func (f *consoleFixture) loginChallenge(email string) domain.EmailToken {
	f.t.Helper()
	body := fmt.Sprintf(`{"email":%q,"language":"zh-Hans"}`, email)
	d := payload(f.expect("POST", loginCodePath, body, nil, 200))
	key := fmt.Sprintf("isolated:email_code_login:challenge:{%x}", sha256.Sum256([]byte(strings.ToLower(email))))
	raw, err := f.redis.Get(key)
	var v struct {
		domain.EmailToken
		Key       string `json:"token"`
		Remaining int    `json:"remaining_attempts"`
	}
	if err != nil || json.Unmarshal([]byte(raw), &v) != nil || v.Email != strings.ToLower(email) || v.Type != "email_code_login" || len(v.Code) != 6 || v.Remaining != 5 || v.Key != d["data"] || uuid.Validate(v.Key) != nil || d["result"] != "success" || len(d) != 2 {
		f.t.Fatalf("unexpected challenge %v", err)
	}
	v.Token = v.Key
	return v.EmailToken
}

func TestLoginCodeSend(t *testing.T) {
	f := loginCodeFixture(t)
	const owner = `{"email":"alice@example.org"}`
	f.expect("POST", loginCodePath, owner, nil, 401)
	f.setup()
	f.auth.Config.CodeLogin = false
	f.expect("POST", loginCodePath, owner, nil, 403)
	f.auth.Config.CodeLogin = true
	f.auth.Config.PasswordLogin = false
	f.expect("POST", loginCodePath, `{"email":"alice@example.org","mode":"other"}`, nil, 422)
	unknown := f.loginChallenge("unknown@example.org")
	if unknown.Account != nil {
		t.Fatal("unexpected account")
	}
	if _, ok, err := f.auth.Sessions.ClaimAccountMail(t.Context()); err != nil || ok {
		t.Fatal("unexpected mail", err)
	}
	f.auth.Config.AllowRegister = true
	p := f.loginChallenge("New@example.org")
	mail := f.readMail()
	if mail.To != p.Email || mail.Token != p.Token || !strings.Contains(mail.HTML, p.Code) {
		t.Fatal("missing code")
	}
	old := f.loginChallenge("Alice@example.org")
	msg := f.readMail()
	if old.Account == nil || msg.Token != old.Token || msg.To != "alice@example.org" {
		t.Fatal("wrong recipient")
	}
	p = f.loginChallenge("alice@example.org")
	if ok, err := f.auth.Sessions.ActiveLoginChallenge(t.Context(), msg.To, msg.Token); err != nil || ok {
		t.Fatal(err)
	}
	if ok, err := f.auth.Sessions.ActiveLoginChallenge(t.Context(), p.Email, p.Token); err != nil || !ok {
		t.Fatal(err)
	}
	f.expect("POST", loginCodePath, `{"email":"alice@example.org","mode":"end_user"}`, nil, 403)
	f.auth.Config.WebappAccountLogin = true
	f.expect("POST", loginCodePath, `{"email":"alice@example.org","mode":"end_user"}`, nil, 200)
	if d := payload(f.expect("POST", loginCodePath, owner, nil, 429)); d["code"] != "email_code_login_rate_limit_exceeded" {
		t.Fatal(d)
	}
	pgtest.Exec(t, f.db, "update accounts set status='banned'")
	f.expect("POST", loginCodePath, owner, nil, 400)
}

type humanCheck struct{ action string }

func (h *humanCheck) Verify(_ context.Context, token, ip, action string) error {
	h.action = action
	if token != "verified" || ip == "" {
		return domain.ErrHumanVerification
	}
	return nil
}

func TestLoginCodeCloudAdmission(t *testing.T) {
	f := loginCodeFixture(t)
	f.auth.Config.Edition = "CLOUD"
	probe := &humanCheck{}
	f.auth.Human = probe
	f.auth.Config.EmailIPLimit = 2
	f.expect("POST", loginCodePath, `{"email":"new@example.org"}`, nil, 400)
	f.expect("POST", loginCodePath, `{"email":"new@example.org","turnstile_token":"verified"}`, nil, 200)
	if probe.action != "signin_code" {
		t.Fatal(probe.action)
	}
	// The release compares the existing count with >, then increments.
	f.expect("POST", loginCodePath, `{"email":"new@example.org","turnstile_token":"verified"}`, nil, 200)
	probe.action = ""
	f.expect("POST", loginCodePath, `{"email":"new@example.org"}`, nil, 429)
	if probe.action != "" {
		t.Fatal(probe.action)
	}
}
