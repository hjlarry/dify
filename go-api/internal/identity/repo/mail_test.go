package repo_test

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/identity/repo"
)

func TestAccountMailLease(t *testing.T) {
	r := miniredis.RunT(t)
	db := redis.NewClient(&redis.Options{Addr: r.Addr()})
	t.Cleanup(func() { db.Close() })
	exerciseMailQueue(t, db, r.FastForward)
}

func exerciseMailQueue(t *testing.T, db *redis.Client, advance func(time.Duration)) {
	ctx := t.Context()
	prefix := "env-" + uuid.NewString()
	s := repo.NewSessions(db, prefix)
	m := domain.AccountMail{ID: uuid.NewString(), To: "alice@example.org", Subject: "Welcome", HTML: "<p>hello</p>"}
	if err := s.QueueAccountMail(ctx, m, time.Minute); err != nil {
		t.Fatal(err)
	}
	index, key := prefix+":go:account_mail:due", prefix+":go:account_mail:body:"+m.ID
	workers := []*repo.Sessions{s, repo.NewSessions(db, prefix)}
	claim := func() domain.AccountMail {
		t.Helper()
		var wg sync.WaitGroup
		claimed := make(chan domain.AccountMail, len(workers))
		for _, w := range workers {
			wg.Go(func() {
				job, ok, err := w.ClaimAccountMail(ctx)
				if err != nil {
					t.Error(err)
				}
				if ok {
					claimed <- job
				}
			})
		}
		wg.Wait()
		if len(claimed) != 1 {
			t.Fatalf("concurrent claims: %d", len(claimed))
		}
		return <-claimed
	}
	first := claim()
	if first.ID != m.ID || first.Attempts != 0 || first.Lease == "" || first.HTML != m.HTML {
		t.Fatal(first)
	}
	// Expire a dead process's claim while retaining the short-lived message body.
	due := func() {
		t.Helper()
		if err := db.ZAdd(ctx, index, redis.Z{Member: m.ID, Score: 1}).Err(); err != nil {
			t.Fatal(err)
		}
	}
	due()
	next := claim()
	if next.ID != m.ID || next.Lease == first.Lease {
		t.Fatal(next)
	}
	if err := s.SettleAccountMail(ctx, first, 0); !errors.Is(err, domain.ErrUnavailable) {
		t.Fatal("stale settle", err)
	}
	advance(10 * time.Second)
	if err := s.SettleAccountMail(ctx, next, time.Second); err != nil {
		t.Fatal(err)
	}
	if ttl := db.TTL(ctx, key).Val(); ttl > 50*time.Second || ttl <= 0 {
		t.Fatal("retry changed TTL", ttl)
	}
	if _, ok, err := s.ClaimAccountMail(ctx); ok || err != nil {
		t.Fatal("early retry", err)
	}
	due()
	last := claim()
	if last.Attempts != 1 || last.Subject != m.Subject {
		t.Fatal(last)
	}
	if err := s.SettleAccountMail(ctx, last, 0); err != nil || db.Exists(ctx, key).Val() != 0 || db.ZCard(ctx, index).Val() != 0 {
		t.Fatal(err)
	}
	if err := s.QueueAccountMail(ctx, m, time.Minute); err != nil {
		t.Fatal(err)
	}
	advance(2 * time.Minute)
	if _, ok, err := s.ClaimAccountMail(ctx); err != nil || ok || db.ZCard(ctx, index).Val() != 0 {
		t.Fatal("expired", err)
	}
}

func TestAccountMailExportNotice(t *testing.T) {
	server := miniredis.RunT(t)
	db := redis.NewClient(&redis.Options{Addr: server.Addr()})
	defer db.Close()
	queue := repo.NewSessions(db, "export")
	n := &domain.LogExportNotice{Account: uuid.NewString(), Path: "/log-exports/tenant/agent/target/task", Expires: time.Now().UTC().Add(time.Hour)}
	item := domain.AccountMail{ID: uuid.NewString(), Export: n}
	ctx := t.Context()
	if err := queue.QueueAccountMail(ctx, item, time.Hour); err != nil {
		t.Fatal(err)
	}
	saved, ok, err := queue.ClaimAccountMail(ctx)
	if err != nil || !ok || saved.ID != item.ID || saved.Export == nil || *saved.Export != *n || saved.To != "" {
		t.Fatal(saved, err)
	}
	if err := queue.SettleAccountMail(ctx, saved, 0); err != nil {
		t.Fatal(err)
	}
	n.Path = "https://example.org/external"
	if err := queue.QueueAccountMail(ctx, item, time.Hour); err == nil {
		t.Fatal("accepted external link")
	}
}
