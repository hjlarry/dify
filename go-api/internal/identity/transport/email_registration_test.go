package transport_test

import (
	"strings"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

const emailRegister = "/console/api/email-register"
const sendRegister = emailRegister + "/send-email"
const verifyRegister = emailRegister + "/validity"

func (f *consoleFixture) registrationChallenge(email string) domain.EmailToken {
	f.t.Helper()
	res := payload(f.expect("POST", sendRegister, `{"email":"`+email+`"}`, nil, 200))
	t, err := f.auth.Sessions.ReadEmailToken(f.t.Context(), "email_register", res["data"].(string))
	if err != nil || t.Phase != "" || t.Account != nil || len(t.Code) != 6 {
		f.t.Fatal(err)
	}
	return t
}

func TestEmailRegistrationCode(t *testing.T) {
	f := mailFixture(t)
	f.expect("POST", sendRegister, ownerBody, nil, 401)
	f.setup()
	f.expect("POST", sendRegister, ownerBody, nil, 403)
	f.auth.Config.AllowRegister = true
	f.auth.Config.PasswordLogin = false
	f.expect("POST", sendRegister, ownerBody, nil, 403)
	f.auth.Config.PasswordLogin = true
	p := f.registrationChallenge("Alice@example.org")
	m := f.readMail()
	if m.To != "alice@example.org" || strings.Contains(m.HTML, `class="code"`) || !strings.Contains(m.HTML, "https://studio.example.org/signin") || !strings.Contains(m.HTML, "https://studio.example.org/reset-password") {
		t.Fatal(m.To)
	}
	if d := payload(f.expect("POST", sendRegister, ownerBody, nil, 429)); d["code"] != "email_register_rate_limit_exceeded" {
		t.Fatal(d)
	}
	p = f.registrationChallenge("New@example.org")
	if m = f.readMail(); m.To != "new@example.org" || !strings.Contains(m.HTML, p.Code) || m.TokenType != "email_register" {
		t.Fatal(m.To)
	}
	wrong := p
	wrong.Email = "not-mine@example.org"
	f.expect("POST", verifyRegister, proofBody(wrong, p.Code), nil, 400)
	f.expect("POST", forgotPath+"/validity", proofBody(p, p.Code), nil, 400)
	f.expect("POST", verifyRegister, proofBody(p, "invalid"), nil, 400)
	d := payload(f.expect("POST", verifyRegister, proofBody(p, p.Code), nil, 200))
	if d["is_valid"] != true || d["email"] != "new@example.org" || d["token"] == p.Token {
		t.Fatal(d)
	}
	f.expect("POST", verifyRegister, proofBody(p, p.Code), nil, 400)
	next, err := f.auth.Sessions.ReadEmailToken(t.Context(), "email_register", d["token"].(string))
	if err != nil || next.Phase != "register" || next.Email != p.Email {
		t.Fatal(err)
	}
	if n, err := f.auth.Sessions.EmailFailures(t.Context(), "email_register_error_rate_limit", p.Email); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	p = f.registrationChallenge("other@example.org")
	for range 6 {
		f.expect("POST", verifyRegister, proofBody(p, "wrong"), nil, 400)
	}
	if d := payload(f.expect("POST", verifyRegister, proofBody(p, p.Code), nil, 429)); d["code"] != "email_register_limit" {
		t.Fatal(d)
	}
	f.redis.FastForward(25 * time.Hour)
	f.expect("POST", verifyRegister, proofBody(p, p.Code), nil, 400)
}
