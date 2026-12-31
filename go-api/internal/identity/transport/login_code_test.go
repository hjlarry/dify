package transport_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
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
	body := fmt.Sprintf(`{"email":%q,"language":"zh-Hans","turnstile_token":"verified"}`, email)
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

const loginCodeVerify = loginCodePath + "/validity"

func loginCodeBody(p domain.EmailToken, extra string) string {
	return fmt.Sprintf(`{"email":%q,"token":%q,"code":%q%s}`, p.Email, p.Token, base64.StdEncoding.EncodeToString([]byte(p.Code)), extra)
}

func (f *consoleFixture) checkLoginCode(p domain.EmailToken, extra string, status int) cookies {
	f.t.Helper()
	w := f.expect("POST", loginCodeVerify, loginCodeBody(p, extra), nil, status)
	jar := collect(w)
	if status == 200 {
		d := payload(w)
		if len(jar) != 3 || w.Header().Get("Cache-Control") != "no-store" || len(d) != 1 || d["result"] != "success" {
			f.t.Fatal("unexpected session response")
		}
	} else if len(jar) != 0 {
		f.t.Fatal("rejected request created a session")
	}
	return jar
}

func TestLoginCodeSession(t *testing.T) {
	f := loginCodeFixture(t)
	owner := f.setup()
	expected := payload(f.expect("GET", "/identity", "", owner, 200))
	p := f.loginChallenge("Alice@example.org")
	f.readMail()
	bad := p
	bad.Code = "123456"
	if p.Code == bad.Code {
		bad.Code = "654321"
	}
	f.checkLoginCode(bad, "", 400)
	f.checkLoginCode(p, `,"timezone":"invalid/zone"`, 422)
	jar := f.checkLoginCode(p, "", 200)
	if got := payload(f.expect("GET", "/identity", "", jar, 200)); got["account"] != expected["account"] || got["tenant"] != expected["tenant"] {
		t.Fatal(got)
	}
	f.checkLoginCode(p, "", 400)
	p = f.loginChallenge("alice@example.org")
	pgtest.Exec(t, f.db, "update accounts set status='banned'")
	f.checkLoginCode(p, "", 400)
	pgtest.Exec(t, f.db, "update accounts set status='active'")
	f.checkLoginCode(p, "", 400)
}

func TestLoginCodeProvision(t *testing.T) {
	f := loginCodeFixture(t)
	f.setup()
	f.auth.Config.AllowRegister = true
	p := f.loginChallenge("Creator@gmail.com")
	f.readMail()
	f.checkLoginCode(p, "", 400)
	if a, err := f.auth.Accounts.EmailAccount(t.Context(), p.Email); err != nil || a.ID != "" {
		t.Fatal(a, err)
	}
	f.auth.Config.AllowCreateWorkspace = true
	p = f.loginChallenge(p.Email)
	jar := f.checkLoginCode(p, `,"language":"zh-Hans","timezone":"Asia/Tokyo"`, 200)
	profile := payload(f.expect("GET", "/console/api/account/profile", "", jar, 200))
	if profile["email"] != p.Email || profile["is_password_set"] != false || profile["timezone"] != "Asia/Tokyo" || profile["has_owned_tenant"] != true {
		t.Fatal(profile)
	}
	alias := f.loginChallenge("creator+alias@gmail.com")
	d := payload(f.expect("POST", loginCodeVerify, loginCodeBody(alias, ""), nil, 400))
	if d["code"] != "normalized_email_already_in_use" {
		t.Fatal(d)
	}
}

func TestLoginCodeInvitation(t *testing.T) {
	f := loginCodeFixture(t)
	owner := f.setup()
	workspace := payload(f.expect("GET", "/identity", "", owner, 200))["tenant"].(string)
	id := uuid.NewString()
	pgtest.Exec(t, f.db, `insert into accounts(id,email,name,status) values ($1,'guest@example.org','Guest','pending')`, id)
	const source = "isolated:member_invite:token:link"
	if err := f.redis.Set(source, fmt.Sprintf(`{"account_id":%q,"workspace_id":%q,"email":"guest@example.org","role":"editor","requires_setup":true}`, id, workspace)); err != nil {
		t.Error(err)
	}
	f.redis.SetTTL(source, time.Hour)
	p := f.loginChallenge("Guest@example.org")
	f.checkLoginCode(p, `,"invite_token":"not-live"`, 400)
	p = f.loginChallenge(p.Email)
	jar := f.checkLoginCode(p, `,"invite_token":"link"`, 200)
	if active, err := f.auth.Accounts.HasActiveWorkspace(t.Context(), id); err != nil || active || !f.redis.Exists(source) {
		t.Fatal("unexpected invitation acceptance", err)
	}
	f.expect("GET", "/identity", "", jar, 401)
	f.auth.Config.AllowCreateWorkspace = true
	p = f.loginChallenge(p.Email)
	jar = f.checkLoginCode(p, `,"invite_token":"link"`, 200)
	if d := payload(f.expect("GET", "/identity", "", jar, 200)); d["tenant"] == workspace || !f.redis.Exists(source) {
		t.Fatal(d)
	}
}

func TestLoginCodeEndUser(t *testing.T) {
	f := loginCodeFixture(t)
	f.setup()
	f.auth.Config.WebappAccountLogin = true
	f.auth.Config.AllowRegister = true
	f.auth.Config.AllowCreateWorkspace = true
	p := f.loginChallenge("alice+separate@example.org")
	f.checkLoginCode(p, `,"mode":"end_user","invite_token":"x"`, 400)
	jar := f.checkLoginCode(p, `,"mode":"end_user"`, 200)
	f.expect("GET", "/identity", "", jar, 401)
	a, err := f.auth.Accounts.EmailAccount(t.Context(), p.Email)
	if err != nil || a.ID == "" || a.Status != "uninitialized" || a.Email != p.Email {
		t.Fatal(a, err)
	}
	if found, err := f.auth.Accounts.HasActiveWorkspace(t.Context(), a.ID); err != nil || found {
		t.Fatal(found, err)
	}
	p = f.loginChallenge(p.Email)
	jar = f.checkLoginCode(p, "", 200)
	if d := payload(f.expect("GET", "/identity", "", jar, 200)); d["account"] != a.ID {
		t.Fatal(d)
	}
}

func TestLoginCodeCloudVerification(t *testing.T) {
	f := loginCodeFixture(t)
	f.auth.Config.Edition = "CLOUD"
	f.auth.Config.AllowRegister = true
	f.auth.Config.TurnstileVerifyRequired = true
	probe := &humanCheck{}
	f.auth.Human = probe
	p := f.loginChallenge("cloud@example.org")
	f.readMail()
	f.checkLoginCode(p, "", 400)
	if probe.action != "signin_code_verify" {
		t.Fatal(probe.action)
	}
	const human = `,"turnstile_token":"verified"`
	f.checkLoginCode(p, human, 400)
	a, err := f.auth.Accounts.EmailAccount(t.Context(), p.Email)
	if err != nil || a.Status != "uninitialized" {
		t.Fatal(a, err)
	}
	f.auth.Config.AllowCreateWorkspace = true
	p = f.loginChallenge(p.Email)
	jar := f.checkLoginCode(p, human, 200)
	if d := payload(f.expect("GET", "/identity", "", jar, 200)); d["account"] != a.ID {
		t.Fatal(d)
	}
	active, err := f.auth.Accounts.SessionStatus(t.Context(), a.ID)
	if active != "active" || err != nil {
		t.Fatal(active, err)
	}
}
