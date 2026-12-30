package transport_test

import (
	"context"
	"net/http/httptest"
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

func (f *consoleFixture) registrationProof(email string) string {
	f.t.Helper()
	p := f.registrationChallenge(email)
	f.readMail()
	f.expect("POST", emailRegister, passwordBody(p.Token), nil, 400)
	return payload(f.expect("POST", verifyRegister, proofBody(p, p.Code), nil, 200))["token"].(string)
}

func TestEmailRegistrationFinish(t *testing.T) {
	f := mailFixture(t)
	f.setup()
	f.auth.Config.AllowRegister = true
	token := f.registrationProof("New@example.org")
	body := strings.TrimSuffix(passwordBody(token), "}") + `,"language":"zh-Hans","timezone":"Europe/Berlin"}`
	f.expect("POST", emailRegister, strings.Replace(body, "Europe/Berlin", "Bad/Zone", 1), nil, 422)
	f.expect("POST", emailRegister, strings.Replace(body, "Fresh5678", "Different012", 1), nil, 400)
	if d := payload(f.expect("POST", emailRegister, body, nil, 400)); d["code"] != "not_allowed_create_workspace" {
		t.Fatal(d)
	}
	f.auth.Config.AllowCreateWorkspace = true
	const attempts = 12
	results := make(chan *httptest.ResponseRecorder, attempts)
	for range attempts {
		go func() { results <- f.send("POST", emailRegister, body, nil, true) }()
	}
	var ok *httptest.ResponseRecorder
	for range attempts {
		r := <-results
		switch r.Code {
		case 200:
			if ok != nil {
				t.Error("proof used twice")
			}
			ok = r
		case 400:
			if payload(r)["code"] != "invalid_or_expired_token" {
				t.Error(r.Body.String())
			}
		default:
			t.Error(r.Code, r.Body.String())
		}
	}
	if ok == nil || len(collect(ok)) > 0 {
		t.Fatal("expected one successful token response without cookies")
	}
	d := payload(ok)
	tokens := d["data"].(map[string]any)
	jar := cookies{}
	for _, key := range []string{"access_token", "refresh_token", "csrf_token"} {
		v, _ := tokens[key].(string)
		if v == "" {
			t.Fatal(key)
		}
		jar[f.auth.Config.CookieName(key)] = v
	}
	if d["result"] != "success" || len(tokens) != 3 {
		t.Fatal("invalid session shape")
	}
	profile := payload(f.expect("GET", "/console/api/account/profile", "", jar, 200))
	if profile["email"] != "new@example.org" || profile["interface_language"] != "zh-Hans" || profile["timezone"] != "Europe/Berlin" {
		t.Fatal(profile)
	}
	f.expect("POST", emailRegister, body, nil, 400)
	login := strings.Replace(loginJSON("Fresh5678"), "Alice@example.org", "new@example.org", 1)
	f.expect("POST", "/console/api/login", login, nil, 200)
}

func TestEmailRegistrationDeferredWorkspace(t *testing.T) {
	f := mailFixture(t)
	f.auth.Config.Edition = "CLOUD"
	f.auth.Config.AllowRegister = true
	token := f.registrationProof("cloud@example.org")
	body := strings.TrimSuffix(passwordBody(token), "}") + `,"language":"unsupported"}`
	f.expect("POST", emailRegister, body, nil, 200)
	f.expect("POST", emailRegister, body, nil, 400)
	var ok bool
	if err := f.db.QueryRow(t.Context(), `select status='uninitialized' and interface_language='en-US' and
 first_workspace_created_at is null and not exists(select 1 from tenants) from accounts where email='cloud@example.org'`).Scan(&ok); err != nil || !ok {
		t.Fatal(ok, err)
	}
}

type uncertainCreation struct {
	domain.AccountStore
	calls int
}

func (s *uncertainCreation) RegisterAccount(context.Context, domain.Registration) error {
	s.calls++
	return domain.ErrCommitUncertain
}

func TestEmailRegistrationAmbiguousCommit(t *testing.T) {
	f := mailFixture(t)
	f.auth.Config.Edition = "CLOUD"
	f.auth.Config.AllowRegister = true
	token := f.registrationProof("uncertain@example.org")
	store := &uncertainCreation{AccountStore: f.auth.Accounts}
	f.auth.Accounts = store
	_, err := f.auth.RegisterEmail(t.Context(), token, "Fresh5678", "Fresh5678", "", "", "::1")
	if err != domain.ErrCommitUncertain {
		t.Fatal(err)
	}
	f.expect("POST", emailRegister, passwordBody(token), nil, 400)
	if store.calls != 1 {
		t.Fatal("uncertain registration retried")
	}
}

func TestEmailRegistrationExistingAlias(t *testing.T) {
	f := mailFixture(t)
	f.auth.Config.Edition = "CLOUD"
	f.auth.Config.AllowRegister = true
	first := f.registrationProof("work@gmail.com")
	alias := f.registrationProof("wo.rk+alias@googlemail.com")
	f.expect("POST", emailRegister, passwordBody(first), nil, 200)
	if d := payload(f.expect("POST", emailRegister, passwordBody(alias), nil, 400)); d["code"] != "email_already_in_use" {
		t.Fatal(d)
	}
	if d := payload(f.expect("POST", emailRegister, passwordBody(alias), nil, 400)); d["code"] != "invalid_or_expired_token" {
		t.Fatal(d)
	}
}
