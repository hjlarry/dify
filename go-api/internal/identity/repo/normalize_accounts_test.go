package repo

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

// spec: account-email-identity/dry-run-reports-without-writing
// spec: account-email-identity/apply-recomputes-every-account-and-is-idempotent
// spec: account-email-identity/duplicate-groups-are-reported
func TestNormalizeAccounts(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Open(t)
	s := New(db, t.TempDir())
	pgtest.Exec(t, db, `INSERT INTO accounts(name,email,normalized_email,updated_at) VALUES
 ('1','A.b+tag@googlemail.com',NULL,'2023-01-01'),('2','ab@gmail.com','ab@gmail.com','2023-01-01'),
 ('3','A@ME.com','A@ME.com','2023-01-01'),('4','a@icloud.com','a@icloud.com','2023-01-01')`)
	dry, err := s.BackfillAccountEmails(ctx, 2, false)
	if err != nil || dry.Scanned != 4 || dry.Changed != 2 || dry.Skipped != 0 || len(dry.Duplicates) != 0 {
		t.Fatal(dry, err)
	}
	actual, err := s.BackfillAccountEmails(ctx, 1, true)
	if err != nil || actual.Scanned != 4 || actual.Changed != 2 || len(actual.Duplicates) != 4 || actual.Duplicates[0].Normalized != "a@icloud.com" {
		t.Fatal(actual, err)
	}
	if r, err := s.BackfillAccountEmails(ctx, 5, true); err != nil || r.Changed != 0 || len(r.Duplicates) != 4 {
		t.Fatal(r, err)
	}
	stored, err := s.BackfillAccountEmails(ctx, 2, false)
	if err != nil || stored.Changed != 0 || len(stored.Duplicates) != 4 || stored.Duplicates[2].Normalized != "ab@gmail.com" {
		t.Fatal(stored, err)
	}
	var n int
	if err = db.QueryRow(ctx, "SELECT count(*) FROM accounts WHERE updated_at='2023-01-01'").Scan(&n); err != nil || n != 4 {
		t.Fatal(n, err)
	}
}

// spec: account-email-identity/exact-address-wins-then-the-oldest-equivalent-account
func TestResolveEquivalentEmail(t *testing.T) {
	db := pgtest.Open(t)
	s := New(db, t.TempDir())
	pgtest.Exec(t, db, `INSERT INTO accounts(name,email,normalized_email,created_at) VALUES
 ('older','a.b+tag@googlemail.com','ab@gmail.com','2022-01-01'),
 ('newer','ab@gmail.com','ab@gmail.com','2023-01-01')`)
	for input, want := range map[string]string{
		"ab@gmail.com":       "ab@gmail.com",
		"ab+other@gmail.com": "a.b+tag@googlemail.com",
	} {
		got, err := s.EmailAccount(t.Context(), input)
		if err != nil || got.Email != want {
			t.Errorf("%q resolved to %q, want %q: %v", input, got.Email, want, err)
		}
	}
}

// spec: account-email-identity/address-equivalent-to-another-account-is-refused
// spec: account-email-identity/own-provider-alias-is-allowed
// spec: account-email-identity/current-address-is-refused-and-linked-sign-ins-are-kept
func TestChangeEquivalentEmail(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Open(t)
	s := New(db, t.TempDir())
	pgtest.Exec(t, db, `INSERT INTO accounts(name,email,normalized_email,status) VALUES
 ('owner','A.B@gmail.com','ab@gmail.com','active'),
 ('other','Other@example.com','other@example.com','active'),
 ('another','elsewhere@gmail.com','elsewhere@gmail.com','active')`)
	a, err := s.EmailAccount(ctx, "A.B@gmail.com")
	if err != nil || a.ID == "" {
		t.Fatal(a, err)
	}
	pgtest.Exec(t, db, `INSERT INTO account_integrates(account_id,provider,open_id,encrypted_token) VALUES($1,'github','bound','stored')`, a.ID)
	for _, taken := range []string{"a.b@gmail.com", "other@example.com", "else.where+tag@googlemail.com"} {
		if err := s.ResetEmail(ctx, a.ID, a.Email, taken); !errors.Is(err, domain.ErrEmailInUse) {
			t.Fatalf("changing to %q: %v", taken, err)
		}
		if bound, err := s.Integrations(ctx, a.ID); err != nil || bound["github"] == 0 {
			t.Fatal(bound, err)
		}
	}
	const ownAlias = "ab+mine@googlemail.com"
	if err := s.ResetEmail(ctx, a.ID, a.Email, ownAlias); err != nil {
		t.Fatal(err)
	}
	if changed, err := s.EmailAccount(ctx, ownAlias); err != nil || changed.ID != a.ID || changed.Email != ownAlias {
		t.Fatal(changed, err)
	}
}

// spec: account-email-identity/account-changed-during-the-run-is-skipped
func TestBackfillSkipsConcurrentEmailChange(t *testing.T) {
	db := pgtest.Open(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	pgtest.Exec(t, db, "INSERT INTO accounts(name,email) VALUES('owner','old@example.com')")
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// The scan sees the old address. Keep the row locked until the backfill
	// attempts to write, then commit the newer address.
	if _, err := tx.Exec(ctx, "UPDATE accounts SET email='new@example.com',normalized_email='new@example.com'"); err != nil {
		t.Fatal(err)
	}
	s := New(db, t.TempDir())
	var report NormalizationReport
	done := make(chan error, 1)
	go func() {
		r, err := s.BackfillAccountEmails(ctx, 5, true)
		report = r
		done <- err
	}()
	for {
		var blocked bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM pg_locks WHERE NOT granted AND pg_backend_pid()=ANY(pg_blocking_pids(pid)))`).Scan(&blocked); err != nil {
			t.Fatal(err)
		}
		if blocked {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("backfill did not wait for the update: %v", err)
		case <-time.After(10 * time.Millisecond):
		}
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil || report.Skipped != 1 || report.Changed != 0 || report.Scanned != 1 {
		t.Fatal(report, err)
	}
	var current string
	if err := db.QueryRow(ctx, "SELECT normalized_email FROM accounts WHERE email='new@example.com'").Scan(&current); err != nil || current != "new@example.com" {
		t.Fatal("concurrent change was lost", current, err)
	}
}
