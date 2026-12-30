package transport_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"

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
