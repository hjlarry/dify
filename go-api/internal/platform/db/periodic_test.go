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
	t.Cleanup(func() { _ = conn.Close() })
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

func TestCalendarOwnership(t *testing.T) {
	cache := miniredis.RunT(t)
	conn := redis.NewClient(&redis.Options{Addr: cache.Addr()})
	t.Cleanup(func() { _ = conn.Close() })
	p := Periodic{Cache: conn, Prefix: "calendar", Logger: slog.Default(), LeaseTTL: 25 * time.Hour}
	var count atomic.Int32
	at := time.Now()
	run := func() {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		first := true
		err := p.RunCalendar(ctx, "midnight", func(base time.Time) (time.Time, error) {
			if first {
				first = false
				return at, nil
			}
			cancel()
			return base.Add(24 * time.Hour), nil
		}, func(context.Context) error {
			if ttl := cache.TTL("calendar:midnight"); ttl != 25*time.Hour {
				t.Errorf("calendar lease=%s", ttl)
			}
			count.Add(1)
			return nil
		})
		if !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
	}
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(run)
	}
	wg.Wait()
	run()
	if count.Load() != 1 {
		t.Fatal("duplicate calendar slot", count.Load())
	}
	if err := p.RunCalendar(t.Context(), "bad", func(base time.Time) (time.Time, error) { return base, nil }, func(context.Context) error { return nil }); err == nil {
		t.Fatal("accepted non-advancing clock")
	}
}
