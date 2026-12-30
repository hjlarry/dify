package db

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func TestPeriodicOwnership(t *testing.T) {
	cache := miniredis.RunT(t)
	conn := redis.NewClient(&redis.Options{Addr: cache.Addr()})
	t.Cleanup(func() { conn.Close() })
	jobs := Periodic{Cache: conn, Prefix: "local", Logger: slog.Default()}
	ctx := t.Context()
	const interval = time.Hour
	at := time.Unix(3600, 0)
	var n atomic.Int32
	run := func(context.Context) error { n.Add(1); return nil }
	var workers sync.WaitGroup
	for i := range 12 {
		workers.Go(func() {
			if err := jobs.runSlot(ctx, "cleanup", interval, at.Add(time.Minute*time.Duration(i)), run); err != nil {
				t.Error(err)
			}
		})
	}
	workers.Wait()
	if n.Load() != 1 || cache.TTL("local:cleanup:1") != 2*interval || cache.Exists("local:cleanup") {
		t.Fatal(n.Load(), cache.Keys())
	}
	// A scan that spans a slot boundary still owns its lease.
	if err := jobs.runSlot(ctx, "cleanup", interval, at.Add(interval), func(lease context.Context) error {
		if err := jobs.runSlot(ctx, "cleanup", interval, at.Add(2*interval), run); err != nil {
			return err
		}
		if n.Load() != 1 || lease.Err() != nil {
			t.Error("overlapping scan")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := jobs.runSlot(ctx, "cleanup", interval, at.Add(2*interval), run); err != nil || n.Load() != 2 {
		t.Fatal(err, n.Load())
	}
	alt := jobs
	alt.Prefix = "other"
	if err := alt.runSlot(ctx, "cleanup", interval, at, run); err != nil || n.Load() != 3 {
		t.Fatal(err, n.Load())
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := jobs.Run(canceled, "cleanup", interval, run); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
