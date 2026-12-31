package repo_test

import (
	"errors"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/identity/repo"
)

func TestChangeEmailCredential(t *testing.T) {
	server := miniredis.RunT(t)
	db := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = db.Close() })
	exerciseChangeEmail(t, db)
}

func exerciseChangeEmail(t *testing.T, db *redis.Client) {
	ctx := t.Context()
	s := repo.NewSessions(db, "test")
	const kind = "change_email"
	id := uuid.NewString()
	initial := domain.EmailToken{Token: uuid.NewString(), Type: kind, Account: &id, Email: "old@example.org", OldEmail: "old@example.org", Code: "111111", ChangePhase: "old_email"}
	if err := s.CreateEmailToken(ctx, initial, time.Minute, nil); err != nil {
		t.Fatal(err)
	}
	read := func(token string) domain.EmailToken {
		t.Helper()
		v, err := s.ReadEmailToken(ctx, kind, token)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	old := read(initial.Token)
	checked := old
	checked.Token = uuid.NewString()
	checked.ChangePhase = "old_email_verified"
	if err := s.ExchangeEmailToken(ctx, old, &checked, time.Minute, ""); err != nil {
		t.Fatal(err)
	}
	proof := read(checked.Token)
	next := domain.EmailToken{Type: kind, Account: &id, Email: "new@example.org", OldEmail: old.Email, ChangePhase: "new_email", Code: "222222", Predecessor: &proof}
	const n = 10
	results := make(chan error, n)
	for range n {
		go func() {
			challenge := next
			challenge.Token = uuid.NewString()
			m := domain.AccountMail{ID: uuid.NewString(), To: challenge.Email, Subject: "code", HTML: "sample", Token: challenge.Token, TokenType: kind}
			results <- s.CreateEmailToken(ctx, challenge, time.Minute, &m)
		}()
	}
	issued := 0
	for range n {
		if err := <-results; err == nil {
			issued++
		} else if !errors.Is(err, domain.ErrInvite) {
			t.Error(err)
		}
	}
	if issued != 1 {
		t.Fatal("issued", issued)
	}
	m, ok, err := s.ClaimAccountMail(ctx)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	current := read(m.Token)
	if current.Email != next.Email || current.Predecessor != nil || current.ChangePhase != "new_email" {
		t.Fatal("wrong replacement")
	}
	if _, ok, err := s.ClaimAccountMail(ctx); ok || err != nil {
		t.Fatal("duplicate mail", err)
	}
	if err = s.ExchangeEmailToken(ctx, proof, nil, 0, ""); !errors.Is(err, domain.ErrInvite) {
		t.Fatal(err)
	}
	if err = s.ExchangeEmailToken(ctx, current, nil, 0, ""); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ReadEmailToken(ctx, kind, current.Token); !errors.Is(err, domain.ErrInvite) {
		t.Fatal(err)
	}
}
