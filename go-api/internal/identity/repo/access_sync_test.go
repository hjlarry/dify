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

func TestAccessSyncLease(t *testing.T) {
	r := miniredis.RunT(t)
	db := redis.NewClient(&redis.Options{Addr: r.Addr()})
	t.Cleanup(func() { _ = db.Close() })
	exerciseAccessSync(t, db)
}

func exerciseAccessSync(t *testing.T, db *redis.Client) {
	ctx := t.Context()
	key := "env-" + uuid.NewString()
	a, b := repo.NewSessions(db, key), repo.NewSessions(db, key)
	j := domain.AccessSync{ID: uuid.NewString(), Tenant: uuid.NewString(), Actor: uuid.NewString(), Kind: "app", Member: uuid.NewString()}
	if a.QueueAccessSync(ctx, j) == nil {
		t.Fatal("join required")
	}
	j.Join = uuid.NewString()
	if err := a.QueueAccessSync(ctx, j); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := b.ClaimAccountMail(ctx); ok || err != nil {
		t.Fatal("queue isolation", err)
	}
	claimed, ok, err := b.ClaimAccessSync(ctx)
	if err != nil || !ok || claimed.ID != j.ID || claimed.Join != j.Join {
		t.Fatal(claimed, err)
	}
	if _, ok, err = a.ClaimAccessSync(ctx); ok || err != nil {
		t.Fatal("overlap", err)
	}
	claimed.Kind = "dataset"
	claimed.After = uuid.NewString()
	if err = b.SettleAccessSync(ctx, claimed, time.Minute); err != nil {
		t.Fatal(err)
	}
	if err = b.SettleAccessSync(ctx, claimed, 0); !errors.Is(err, domain.ErrUnavailable) {
		t.Fatal("stale lease", err)
	}
	index := key + ":go:resource_access:due"
	if err = db.ZAdd(ctx, index, redis.Z{Member: j.ID, Score: 1}).Err(); err != nil {
		t.Fatal(err)
	}
	resumed, ok, err := a.ClaimAccessSync(ctx)
	if err != nil || !ok || resumed.After != claimed.After || resumed.Kind != claimed.Kind {
		t.Fatal("restart", resumed, err)
	}
	if err = a.SettleAccessSync(ctx, resumed, 0); err != nil || db.ZCard(ctx, index).Val() != 0 {
		t.Fatal(err)
	}
}
