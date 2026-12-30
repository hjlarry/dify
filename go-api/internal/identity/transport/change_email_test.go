package transport_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

const changeEmailPath = "/console/api/account/change-email"
const checkEmailPath = changeEmailPath + "/check-email-unique"
const integratesPath = "/console/api/account/integrates"

func TestChangeEmailAvailability(t *testing.T) {
	f := fixture(t)
	jar := f.setup()
	id := payload(f.expect("GET", "/identity", "", jar, 200))["account"].(string)
	add := func(email string, status int) {
		t.Helper()
		f.expect("POST", checkEmailPath, fmt.Sprintf(`{"email":%q}`, email), jar, status)
	}
	pgtest.Exec(t, f.db, `insert into accounts(email,name,normalized_email)values ('Legacy@example.org','Legacy',null),('u.s.er@gmail.com','Another','user@gmail.com')`)
	add("not-an-email", 422)
	add("Alice@example.org", 400)
	add("legacy@example.org", 400)
	add("user+work@googlemail.com", 400)
	add("new@example.org", 200)
	pgtest.Exec(t, f.db, `insert into account_integrates(account_id,provider,open_id,encrypted_token)values($1,'github','internal','private'),($1,'custom','external','private')`, id)
	w := f.expect("GET", integratesPath, "", jar, 200)
	if strings.Contains(w.Body.String(), "private") || strings.Contains(w.Body.String(), "internal") {
		t.Fatal("integration secret exposed")
	}
	items := payload(w)["data"].([]any)
	if len(items) != 2 {
		t.Fatal(items)
	}
	github, google := items[0].(map[string]any), items[1].(map[string]any)
	if github["provider"] != "github" || github["created_at"] == nil || github["is_bound"] != true || github["link"] != nil || google["link"] != "https://studio.example.org/console/api/oauth/login/google" || google["is_bound"] != false {
		t.Fatal(items)
	}
}

func TestChangeEmailRollback(t *testing.T) {
	f := fixture(t)
	jar := f.setup()
	ctx := t.Context()
	id := payload(f.expect("GET", "/identity", "", jar, 200))["account"].(string)
	pgtest.Exec(t, f.db, `insert into account_integrates(account_id,provider,open_id,encrypted_token)values($1,'github','bound','private')`, id)
	pgtest.Exec(t, f.db, `create function refuse_unbind() returns trigger language plpgsql as $$begin raise exception 'refuse';end;$$`)
	pgtest.Exec(t, f.db, `create trigger reject_unbind before delete on account_integrates for each row execute function refuse_unbind()`)
	change := func(old, new string) error { return f.auth.Accounts.ResetEmail(ctx, id, old, new) }
	if err := change("alice@example.org", "new@example.org"); err == nil {
		t.Fatal("unexpected update")
	}
	if a, err := f.auth.Accounts.Profile(ctx, id); err != nil || a.Email != "alice@example.org" {
		t.Fatal(a.Email, err)
	}
	if bindings, err := f.auth.Accounts.Integrations(ctx, id); err != nil || len(bindings) != 1 {
		t.Fatal(bindings, err)
	}
	pgtest.Exec(t, f.db, `alter table account_integrates disable trigger reject_unbind`)
	if err := change("old@example.org", "new@example.org"); !errors.Is(err, domain.ErrAccountMissing) {
		t.Fatal(err)
	}
	results := make(chan error, 2)
	for range 2 {
		go func() { results <- change("ALICE@example.org", uuid.NewString()+"@example.org") }()
	}
	e1, e2 := <-results, <-results
	if (e1 == nil) == (e2 == nil) || !errors.Is(errors.Join(e1, e2), domain.ErrAccountMissing) {
		t.Fatal(e1, e2)
	}
	if bindings, err := f.auth.Accounts.Integrations(ctx, id); err != nil || len(bindings) != 0 {
		t.Fatal(bindings, err)
	}
}

func TestChangeEmailJourney(t *testing.T) {
	f := mailFixture(t)
	jar := f.setup()
	cfg := &f.auth.Config
	cfg.ChangeEmail = false
	f.expect("POST", changeEmailPath, ownerBody, jar, 403)
	cfg.ChangeEmail = true
	cfg.ChangeEmailTTL = 5 * time.Minute
	cfg.ChangeEmailLockout = 24 * time.Hour
	ctx := t.Context()
	id := payload(f.expect("GET", "/identity", "", jar, 200))["account"].(string)
	pgtest.Exec(t, f.db, `insert into account_integrates(account_id,provider,open_id,encrypted_token)values($1,'github','ext','token')`, id)
	const validity = changeEmailPath + "/validity"
	const reset = changeEmailPath + "/reset"
	promote := func(body, phase string) string {
		t.Helper()
		d := payload(f.expect("POST", changeEmailPath, body, jar, 200))
		p, err := f.auth.Sessions.ReadEmailToken(ctx, "change_email", d["data"].(string))
		if err != nil || p.ChangePhase != phase || p.Account == nil || *p.Account != id || len(p.Code) != 6 || p.OldEmail != "alice@example.org" {
			t.Fatal(phase, err, p.ChangePhase, p.OldEmail)
		}
		if m := f.readMail(); m.To != p.Email || m.Token != p.Token || !strings.Contains(m.HTML, p.Code) {
			t.Fatal(m.To)
		}
		if _, err = f.auth.VerifyChangeEmail(ctx, uuid.NewString(), p.Email, p.Token, p.Code); !errors.Is(err, domain.ErrEmailToken) {
			t.Fatal(err)
		}
		f.expect("POST", validity, proofBody(p, "wrong"), jar, 400)
		proof := proofBody(p, p.Code)
		next := payload(f.expect("POST", validity, proof, jar, 200))
		if next["email"] != strings.ToLower(p.Email) || next["is_valid"] != true || next["token"] == p.Token {
			t.Fatal(next)
		}
		f.expect("POST", validity, proof, jar, 400)
		if attempts, err := f.auth.Sessions.EmailFailures(ctx, "change_email_error_rate_limit", strings.ToLower(p.Email)); err != nil || attempts != 0 {
			t.Fatal(err, attempts)
		}
		return next["token"].(string)
	}
	newBody := func(token string) string {
		return fmt.Sprintf(`{"email":"New@example.org","phase":"new_email","token":%q}`, token)
	}
	apply := func(token, email string, status int) map[string]any {
		t.Helper()
		return payload(f.expect("POST", reset, fmt.Sprintf(`{"new_email":%q,"token":%q}`, email, token), jar, status))
	}
	f.expect("POST", changeEmailPath, `{"email":"wrong@example.org"}`, jar, 400)
	f.expect("POST", changeEmailPath, newBody(""), jar, 400)
	old := promote(ownerBody, "old_email")
	f.expect("POST", changeEmailPath, ownerBody, jar, 429)
	apply(old, "alice@example.org", 400)
	next := promote(newBody(old), "new_email")
	f.expect("POST", changeEmailPath, newBody(old), jar, 400)
	apply(next, "other@example.org", 400)
	if _, err := f.auth.ResetEmail(ctx, domain.ConsoleSubject{AccountID: uuid.NewString()}, "new@example.org", next); !errors.Is(err, domain.ErrEmailToken) {
		t.Fatal(err)
	}
	if p := apply(next, "NEW@example.org", 200); p["email"] != "new@example.org" || p["id"] != id {
		t.Fatal(p)
	}
	if mail := f.readMail(); mail.To != "new@example.org" || !strings.Contains(mail.HTML, mail.To) {
		t.Fatal(mail.To)
	}
	apply(next, "new@example.org", 400)
	if bound, err := f.auth.Accounts.Integrations(ctx, id); err != nil || len(bound) != 0 {
		t.Fatal(err, bound)
	}
	f.expect("POST", "/console/api/login", loginJSON(testPassword), nil, 401)
	f.expect("POST", "/console/api/login", strings.Replace(loginJSON(testPassword), "Alice@", "new@", 1), nil, 200)
}

func TestChangeEmailLockout(t *testing.T) {
	f := mailFixture(t)
	jar := f.setup()
	cfg := &f.auth.Config
	cfg.ChangeEmail = true
	cfg.ChangeEmailTTL = 5 * time.Minute
	cfg.ChangeEmailLockout = 24 * time.Hour
	token := payload(f.expect("POST", changeEmailPath, ownerBody, jar, 200))["data"].(string)
	proof, err := f.auth.Sessions.ReadEmailToken(t.Context(), "change_email", token)
	if err != nil {
		t.Fatal(err)
	}
	for range 6 {
		f.expect("POST", changeEmailPath+"/validity", proofBody(proof, "wrong"), jar, 400)
	}
	f.expect("POST", changeEmailPath+"/validity", proofBody(proof, proof.Code), jar, 429)
}
