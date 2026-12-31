package repo_test

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/identity/repo"
)

func TestEmailTokenExchange(t *testing.T) {
	r := miniredis.RunT(t)
	db := redis.NewClient(&redis.Options{Addr: r.Addr()})
	t.Cleanup(func() { _ = db.Close() })
	exerciseEmailToken(t, db)
}

func exerciseEmailToken(t *testing.T, db *redis.Client) {
	ctx := t.Context()
	prefix := "token-" + uuid.NewString()
	s := repo.NewSessions(db, prefix)
	account, workspace := uuid.NewString(), uuid.NewString()
	kind, email := "owner_transfer", "owner@example.org"
	raw := domain.EmailToken{Token: uuid.NewString(), Account: &account, Type: kind, Email: email, Workspace: workspace, Code: "038471"}
	create := func() {
		t.Helper()
		if err := s.CreateEmailToken(ctx, raw, time.Minute, nil); err != nil {
			t.Fatal(err)
		}
	}
	create()
	first := raw.Token
	raw.Token = uuid.NewString()
	create()
	if _, err := s.ReadEmailToken(ctx, kind, first); !errors.Is(err, domain.ErrInvite) {
		t.Fatal(err)
	}
	saved, err := s.ReadEmailToken(ctx, kind, raw.Token)
	if err != nil || saved.Code != raw.Code || saved.Account == nil || *saved.Account != account || saved.Workspace != workspace {
		t.Fatal("initial token", err)
	}
	if err = s.RecordEmailFailure(ctx, "failures", email, time.Minute); err != nil {
		t.Fatal(err)
	}
	if n, err := s.EmailFailures(ctx, "failures", email); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	out := domain.EmailToken{Token: uuid.NewString(), Type: kind, Subject: account, Email: email, Workspace: workspace, Code: saved.Code}
	race := func(old domain.EmailToken, next *domain.EmailToken) {
		var won atomic.Int32
		var wg sync.WaitGroup
		for range 12 {
			wg.Go(func() {
				err := repo.NewSessions(db, prefix).ExchangeEmailToken(ctx, old, next, time.Minute, "failures")
				if err == nil {
					won.Add(1)
				} else if !errors.Is(err, domain.ErrInvite) {
					t.Error(err)
				}
			})
		}
		wg.Wait()
		if won.Load() != 1 {
			t.Fatalf("claimed %d times", won.Load())
		}
	}
	race(saved, &out)
	if n, err := s.EmailFailures(ctx, "failures", email); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	verified, err := s.ReadEmailToken(ctx, kind, out.Token)
	if err != nil || verified.Account != nil || verified.Subject != account {
		t.Fatal(err)
	}
	race(verified, nil)
	if db.Exists(ctx, prefix+":"+kind+":account:"+account, prefix+":"+kind+":token:"+out.Token).Val() != 0 {
		t.Fatal("stale transfer")
	}
	for i := range 4 {
		limited, err := s.EmailIPLimited(ctx, "127.0.0.1", 1)
		if err != nil || limited != (i >= 2) {
			t.Fatal(i, limited, err)
		}
	}
	if db.Exists(ctx, prefix+":email_send_ip_limit_freeze:127.0.0.1").Val() != 1 {
		t.Fatal("second violation")
	}
	if n, err := s.ReserveEmail(ctx, "owner_transfer_rate_limit", email, 1, time.Minute); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if n, err := s.ReserveEmail(ctx, "owner_transfer_rate_limit", email, 1, time.Minute); err != nil || n < 1 {
		t.Fatal(n, err)
	}
}

// The account pointer is checked both at verification and at consumption.
// An outstanding proof must not outlive a newer password reset request.
func TestResetTokenExchange(t *testing.T) {
	r := miniredis.RunT(t)
	db := redis.NewClient(&redis.Options{Addr: r.Addr()})
	defer func() { _ = db.Close() }()
	exerciseResetToken(t, db)
}

func exerciseResetToken(t *testing.T, db *redis.Client) {
	ctx := t.Context()
	prefix := "reset-" + uuid.NewString()
	s := repo.NewSessions(db, prefix)
	account := uuid.NewString()
	kind := "reset_password"
	index := prefix + ":" + kind + ":account:" + account
	code := domain.EmailToken{Type: kind, Token: uuid.NewString(), Account: &account, Email: "Owner@example.org", Code: "063278"}
	if err := s.CreateEmailToken(ctx, code, time.Minute, nil); err != nil {
		t.Fatal(err)
	}
	proof, err := s.ReadEmailToken(ctx, kind, code.Token)
	if err != nil || proof.Phase != "" {
		t.Fatal(err)
	}
	db.Del(ctx, index)
	if _, err := s.ReadEmailToken(ctx, kind, code.Token); !errors.Is(err, domain.ErrInvite) {
		t.Fatal(err)
	}
	if err := s.ExchangeEmailToken(ctx, proof, nil, 0, ""); !errors.Is(err, domain.ErrInvite) {
		t.Fatal(err)
	}
	db.Set(ctx, index, code.Token, time.Minute)
	reset := code
	reset.Phase = "reset"
	reset.Token = uuid.NewString()
	attempts := prefix + ":forgot_password_error_rate_limit:owner@example.org"
	db.Set(ctx, attempts, 4, time.Hour)
	if err = s.ExchangeEmailToken(ctx, proof, &reset, time.Minute, "forgot_password_error_rate_limit"); err != nil {
		t.Fatal(err)
	}
	if db.Exists(ctx, attempts).Val() != 0 || db.Get(ctx, index).Val() != reset.Token {
		t.Fatal("rotation not atomic")
	}
	if _, err := s.ReadEmailToken(ctx, kind, code.Token); !errors.Is(err, domain.ErrInvite) {
		t.Fatal(err)
	}
	next, err := s.ReadEmailToken(ctx, kind, reset.Token)
	if err != nil || next.Phase != "reset" || next.Account == nil || *next.Account != account {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var successful atomic.Int32
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := s.ExchangeEmailToken(ctx, next, nil, 0, ""); err == nil {
				successful.Add(1)
			} else if !errors.Is(err, domain.ErrInvite) {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if successful.Load() != 1 || db.Exists(ctx, index).Val() != 0 {
		t.Fatal(successful.Load())
	}
}

func TestRegistrationClaim(t *testing.T) {
	r := miniredis.RunT(t)
	db := redis.NewClient(&redis.Options{Addr: r.Addr()})
	defer func() { _ = db.Close() }()
	ctx := t.Context()
	s := repo.NewSessions(db, "env")
	token := domain.EmailToken{Token: uuid.NewString(), Type: "email_register", Email: "new@example.org", Code: "587310"}
	read := func() domain.EmailToken {
		t.Helper()
		v, err := s.ReadEmailToken(ctx, token.Type, token.Token)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	if err := s.CreateEmailToken(ctx, token, time.Minute, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ClaimRegistration(ctx, read()); !errors.Is(err, domain.ErrInvite) {
		t.Fatal(err)
	}
	next := token
	next.Phase, next.Token = "register", uuid.NewString()
	if err := s.ExchangeEmailToken(ctx, read(), &next, time.Minute, ""); err != nil {
		t.Fatal(err)
	}
	token = next
	verified := read()
	got := make(chan string, 12)
	var wg sync.WaitGroup
	for range cap(got) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if id, err := s.ClaimRegistration(ctx, verified); err == nil {
				got <- id
			} else if !errors.Is(err, domain.ErrInvite) {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if len(got) != 1 {
		t.Fatal(len(got))
	}
	owner := <-got
	key := "env:email_register:token:" + token.Token
	if r.TTL(key+":registration_claim") != r.TTL(key) {
		t.Fatal("inconsistent expiry")
	}
	if err := s.ExchangeEmailToken(ctx, verified, nil, 0, ""); !errors.Is(err, domain.ErrInvite) {
		t.Fatal(err)
	}
	if err := s.SettleRegistration(ctx, verified, "stale", true); !errors.Is(err, domain.ErrInvite) {
		t.Fatal(err)
	}
	if err := s.SettleRegistration(ctx, verified, owner, false); err != nil {
		t.Fatal(err)
	}
	id, err := s.ClaimRegistration(ctx, read())
	if err != nil || id == owner {
		t.Fatal(err)
	}
	if err = s.SettleRegistration(ctx, verified, owner, false); !errors.Is(err, domain.ErrInvite) {
		t.Fatal(err)
	}
	if err = s.SettleRegistration(ctx, verified, id, true); err != nil {
		t.Fatal(err)
	}
	if r.Exists(key) || r.Exists(key+":registration_claim") {
		t.Fatal("registration token survived consumption")
	}
	if _, err = s.ClaimRegistration(ctx, verified); !errors.Is(err, domain.ErrInvite) {
		t.Fatal(err)
	}
	if err = s.CreateEmailToken(ctx, token, time.Minute, nil); err != nil {
		t.Fatal(err)
	}
	id, err = s.ClaimRegistration(ctx, read())
	if err != nil {
		t.Fatal(err)
	}
	r.FastForward(time.Minute)
	if err = s.SettleRegistration(ctx, verified, id, true); !errors.Is(err, domain.ErrInvite) {
		t.Fatal(err)
	}
}
