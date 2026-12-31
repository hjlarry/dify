package repo_test

import (
	"encoding/json"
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

func TestAccountDeletionQueue(t *testing.T) {
	r := miniredis.RunT(t)
	db := redis.NewClient(&redis.Options{Addr: r.Addr()})
	t.Cleanup(func() { _ = db.Close() })
	exerciseAccountDeletion(t, db)
}

func exerciseAccountDeletion(t *testing.T, db *redis.Client) {
	ctx := t.Context()
	s := repo.NewSessions(db, "isolated")
	account := uuid.NewString()
	issue := func() domain.EmailToken {
		t.Helper()
		proof := domain.EmailToken{Type: "account_deletion", Account: &account, Email: "a@example.org", Token: uuid.NewString(), Code: "112233"}
		if err := s.CreateEmailToken(ctx, proof, time.Minute, nil); err != nil {
			t.Fatal(err)
		}
		checked, err := s.ReadEmailToken(ctx, proof.Type, proof.Token)
		if err != nil {
			t.Fatal(err)
		}
		return checked
	}
	old, current := issue(), issue()
	if err := s.QueueAccountDeletion(ctx, old, nil); !errors.Is(err, domain.ErrInvite) {
		t.Fatal(err)
	}
	tenants := []string{uuid.NewString(), uuid.NewString()}
	var wg sync.WaitGroup
	var accepted atomic.Int32
	for range 12 {
		wg.Go(func() {
			if err := s.QueueAccountDeletion(ctx, current, tenants); err == nil {
				accepted.Add(1)
			} else if !errors.Is(err, domain.ErrInvite) {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if accepted.Load() != 1 {
		t.Fatal(accepted.Load())
	}
	if _, err := s.ReadEmailToken(ctx, current.Type, current.Token); !errors.Is(err, domain.ErrInvite) {
		t.Fatal(err)
	}
	const events = "isolated:enterprise:member:sync:queue"
	for _, workspace := range tenants {
		var event map[string]any
		raw, err := db.RPop(ctx, events).Bytes()
		if err != nil || json.Unmarshal(raw, &event) != nil || event["source"] != "account_deleted" || event["workspace_id"] != workspace || event["member_id"] != account || event["type"] != "sync_member_deletion_from_workspace" {
			t.Fatal(event, err)
		}
	}
	if db.LLen(ctx, events).Val() != 0 {
		t.Fatal("duplicate membership event")
	}
	j, ok, err := s.ClaimAccountDeletion(ctx)
	if !ok || err != nil || j.Account != account || j.Email != current.Email || j.Attempts != 0 {
		t.Fatal(ok, err)
	}
	if _, ok, err = s.ClaimAccountDeletion(ctx); ok || err != nil {
		t.Fatal(ok, err)
	}
	if err = s.SettleAccountDeletion(ctx, j, time.Nanosecond); err != nil {
		t.Fatal(err)
	}
	next, ok, err := s.ClaimAccountDeletion(ctx)
	if !ok || err != nil || next.ID != j.ID || next.Attempts != 1 || next.Lease == j.Lease {
		t.Fatal(ok, err)
	}
	if err = s.SettleAccountDeletion(ctx, j, 0); !errors.Is(err, domain.ErrUnavailable) {
		t.Fatal(err)
	}
	if err = s.SettleAccountDeletion(ctx, next, 0); err != nil {
		t.Fatal(err)
	}
	if _, ok, err = s.ClaimAccountDeletion(ctx); ok || err != nil {
		t.Fatal(ok, err)
	}
}
