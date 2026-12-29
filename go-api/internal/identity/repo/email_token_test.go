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
	t.Cleanup(func() { db.Close() })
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
