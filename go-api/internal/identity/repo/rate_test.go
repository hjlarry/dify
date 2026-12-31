package repo_test

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/identity/repo"
)

func TestReserveSharedLimit(t *testing.T) {
	r := miniredis.RunT(t)
	db := redis.NewClient(&redis.Options{Addr: r.Addr()})
	t.Cleanup(func() { _ = db.Close() })
	ctx := t.Context()
	replicas := []*repo.Sessions{repo.NewSessions(db, "env"), repo.NewSessions(db, "env")}
	const bucket = "token_id:token:hash"
	const key = "env:rl:" + bucket
	now := time.Now().Unix()
	if err := db.ZAdd(ctx, key, redis.Z{Score: float64(now - 62), Member: "expired"}, redis.Z{Score: float64(now - 15), Member: "existing"}).Err(); err != nil {
		t.Fatal(err)
	}
	var pass atomic.Int32
	var group sync.WaitGroup
	for i := range 24 {
		group.Go(func() {
			wait, err := replicas[i%2].Reserve(ctx, bucket, 4, time.Minute)
			if err != nil {
				t.Error(err)
			} else if wait == 0 {
				pass.Add(1)
			} else if wait < 35 || wait > 45 {
				t.Errorf("retry in %d", wait)
			}
		})
	}
	group.Wait()
	if pass.Load() != 3 || db.ZCard(ctx, key).Val() != 4 || r.TTL(key) != 2*time.Minute {
		t.Fatal("shared limit", pass.Load(), db.ZCard(ctx, key).Val(), r.TTL(key))
	}
	if wait, err := replicas[0].Reserve(ctx, "account:account:id", 1, time.Minute); err != nil || wait != 0 {
		t.Fatal(wait, err)
	}
	if wait, err := replicas[0].Reserve(ctx, bucket, 0, time.Minute); err != nil || wait != 0 || db.ZCard(ctx, key).Val() != 4 {
		t.Fatal("disabled", wait, err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := replicas[0].Reserve(cancelled, bucket, 4, time.Minute); err == nil {
		t.Fatal("cancelled request succeeded")
	}
}
