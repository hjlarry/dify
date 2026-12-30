package transport_test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

type accountSink struct{}

func (accountSink) Send(context.Context, string, string, string, string) error { return nil }

func mailFixture(t *testing.T) *consoleFixture {
	f := fixture(t)
	f.auth.Config.EmailIPLimit = 50
	f.auth.Config.RegisterTTL = 5 * time.Minute
	f.auth.Config.RegisterLockout = 24 * time.Hour
	f.auth.Config.ResetTTL = 5 * time.Minute
	f.auth.Config.ResetLockout = 24 * time.Hour
	f.auth.Mail = accountSink{}
	return f
}

func (f *consoleFixture) readMail() domain.AccountMail {
	f.t.Helper()
	ctx := f.t.Context()
	mail, ok, err := f.auth.Sessions.ClaimAccountMail(ctx)
	if !ok || err != nil {
		f.t.Fatal(ok, err)
	}
	if err = f.auth.Sessions.SettleAccountMail(ctx, mail, 0); err != nil {
		f.t.Fatal(err)
	}
	return mail
}

const forgotPath = "/console/api/forgot-password"
const resetPath = "/console/api/reset-password"
const ownerBody = `{"email":"Alice@example.org","language":"zh-Hans"}`

func (f *consoleFixture) passwordProof(path, body string) domain.EmailToken {
	f.t.Helper()
	d := payload(f.expect("POST", path, body, nil, 200))
	token := d["data"].(string)
	if uuid.Validate(token) != nil || d["result"] != "success" {
		f.t.Fatal(d)
	}
	proof, err := f.auth.Sessions.ReadEmailToken(f.t.Context(), "reset_password", token)
	if err != nil || len(proof.Code) != 6 || proof.Phase != "" {
		f.t.Fatal(err)
	}
	return proof
}

func proofBody(p domain.EmailToken, code string) string {
	return fmt.Sprintf(`{"email":%q,"token":%q,"code":%q}`, p.Email, p.Token, code)
}
func passwordBody(token string) string {
	return fmt.Sprintf(`{"token":%q,"new_password":"Fresh5678","password_confirm":"Fresh5678"}`, token)
}

func TestPasswordReset(t *testing.T) {
	f := mailFixture(t)
	f.expect("POST", forgotPath, ownerBody, nil, 401)
	f.setup()
	f.auth.Config.PasswordLogin = false
	f.expect("POST", forgotPath, ownerBody, nil, 403)
	f.auth.Config.PasswordLogin = true
	f.expect("POST", forgotPath, `{"email":"bad"}`, nil, 422)
	p := f.passwordProof(forgotPath, ownerBody)
	mail := f.readMail()
	if mail.To != "alice@example.org" || !strings.Contains(mail.HTML, p.Code) || mail.Token != p.Token || mail.TokenType != p.Type {
		t.Fatal(mail.To)
	}
	if data := payload(f.expect("POST", resetPath, ownerBody, nil, 429)); data["code"] != "password_reset_rate_limit_exceeded" {
		t.Fatal(data)
	}
	const verify = forgotPath + "/validity"
	wrong := p
	wrong.Email = "wrong@example.org"
	f.expect("POST", verify, proofBody(wrong, p.Code), nil, 400)
	f.expect("POST", verify, proofBody(p, "wrong"), nil, 400)
	d := payload(f.expect("POST", verify, proofBody(p, p.Code), nil, 200))
	if d["is_valid"] != true || d["email"] != p.Email || d["token"] == p.Token {
		t.Fatal(d)
	}
	f.expect("POST", verify, proofBody(p, p.Code), nil, 400)
	const reset = forgotPath + "/resets"
	body := passwordBody(d["token"].(string))
	f.expect("POST", reset, strings.Replace(body, "Fresh5678", "bad", 1), nil, 422)
	f.expect("POST", reset, strings.Replace(body, "Fresh5678", "Other5678", 1), nil, 400)
	var wg sync.WaitGroup
	results := make(chan int, 12)
	for range cap(results) {
		wg.Add(1)
		go func() { defer wg.Done(); results <- f.send("POST", reset, body, nil, false).Code }()
	}
	wg.Wait()
	close(results)
	successes := 0
	for status := range results {
		if status == 200 {
			successes++
		} else if status != 400 {
			t.Fatal(status)
		}
	}
	if successes != 1 {
		t.Fatal(successes)
	}
	f.expect("POST", "/console/api/login", loginJSON(testPassword), nil, 401)
	f.expect("POST", "/console/api/login", loginJSON("Fresh5678"), nil, 200)
	f.expect("POST", reset, body, nil, 400)
}

func TestPasswordResetStoredAddress(t *testing.T) {
	f := mailFixture(t)
	f.setup()
	pgtest.Exec(t, f.db, `UPDATE accounts SET email='Original.Name@gmail.com',normalized_email='originalname@gmail.com' WHERE email='alice@example.org'`)
	p := f.passwordProof(forgotPath, `{"email":"originalname+alias@googlemail.com"}`)
	if m := f.readMail(); p.Email != "Original.Name@gmail.com" || m.To != p.Email || !strings.Contains(m.HTML, p.Code) {
		t.Fatal(m.To)
	}
	d := payload(f.expect("POST", forgotPath+"/validity", proofBody(p, p.Code), nil, 200))
	pgtest.Exec(t, f.db, `UPDATE accounts SET email='new@example.org',normalized_email='new@example.org' WHERE id=$1`, *p.Account)
	if out := payload(f.expect("POST", forgotPath+"/resets", passwordBody(d["token"].(string)), nil, 400)); out["code"] != "account_not_found" {
		t.Fatal(out)
	}
}

func TestPasswordResetAdmissionAndExpiry(t *testing.T) {
	f := mailFixture(t)
	f.setup()
	f.auth.Config.AllowRegister = true
	const verify = forgotPath + "/validity"
	const apply = forgotPath + "/resets"
	unknown := f.passwordProof(forgotPath, `{"email":"nobody@example.org"}`)
	if m := f.readMail(); unknown.Account != nil || strings.Contains(m.HTML, `class="code"`) || !strings.Contains(m.HTML, "https://studio.example.org/signup") {
		t.Fatal(m.To)
	}
	f.auth.Config.AllowRegister = false
	f.passwordProof(resetPath, `{"email":"second@example.org"}`)
	if m := f.readMail(); strings.Contains(m.HTML, "/signup") || strings.Contains(m.HTML, `class="code"`) {
		t.Fatal(m.To)
	}
	p := f.passwordProof(resetPath, ownerBody)
	f.readMail()
	// Supplying an unverified challenge as a reset proof consumes it.
	f.expect("POST", apply, passwordBody(p.Token), nil, 400)
	f.expect("POST", verify, proofBody(p, p.Code), nil, 400)
	f.redis.FastForward(3 * time.Minute)
	p = f.passwordProof(resetPath, ownerBody)
	f.readMail()
	for range 6 {
		d := payload(f.expect("POST", verify, proofBody(p, "bad"), nil, 400))
		if d["code"] != "email_code_error" {
			t.Fatal(d)
		}
	}
	if d := payload(f.expect("POST", verify, proofBody(p, p.Code), nil, 429)); d["code"] != "email_password_reset_limit" {
		t.Fatal(d)
	}
	f.redis.FastForward(25 * time.Hour)
	f.expect("POST", verify, proofBody(p, p.Code), nil, 400)
	p = f.passwordProof(forgotPath, ownerBody)
	f.readMail()
	d := payload(f.expect("POST", verify, proofBody(p, p.Code), nil, 200))
	f.redis.FastForward(f.auth.Config.ResetTTL)
	f.expect("POST", apply, passwordBody(d["token"].(string)), nil, 400)
	pgtest.Exec(t, f.db, `UPDATE accounts SET status='banned' WHERE email='alice@example.org'`)
	if d := payload(f.expect("POST", resetPath, ownerBody, nil, 400)); d["code"] != "account_banned" {
		t.Fatal(d)
	}
}
