package db_test

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/platform/db"
)

func TestScheduledDeliveries(t *testing.T) {
	ctx := t.Context()
	server := miniredis.RunT(t)
	cache := redis.NewClient(&redis.Options{Addr: server.Addr()})
	defer func() { _ = cache.Close() }()
	q := db.DeliveryQueue{Cache: cache, Prefix: "test:queue"}
	id := uuid.NewString()
	type job struct {
		ID    string
		Value int
	}
	check := func(s string) bool { return s == id }
	now := time.Now()
	if err := q.Schedule(ctx, id, job{id, 1}, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	var body job
	if token, err := q.Claim(ctx, &body, check); token != "" || err != nil {
		t.Fatal("future delivery", token, err)
	}
	due := func() {
		if err := cache.ZAddXX(ctx, q.Prefix+":due", redis.Z{Member: id, Score: 0}).Err(); err != nil {
			t.Fatal(err)
		}
	}
	due()
	var claimed atomic.Int32
	var group sync.WaitGroup
	var receipt string
	for range 16 {
		group.Go(func() {
			var b job
			token, err := q.Claim(ctx, &b, check)
			if err != nil {
				t.Error(err)
			}
			if token != "" && claimed.Add(1) == 1 {
				receipt = token
				if b.ID != id || b.Value != 1 {
					t.Error(b)
				}
			}
		})
	}
	group.Wait()
	if claimed.Load() != 1 {
		t.Fatal(claimed.Load())
	}
	if err := q.Schedule(ctx, id, job{id, 99}, now); err != nil {
		t.Fatal(err)
	}
	if token, err := q.Claim(ctx, &body, check); token != "" || err != nil {
		t.Fatal("duplicate publication was claimed", token, err)
	}
	server.FastForward(db.DeliveryLease - time.Second)
	due()
	if q.Renew(ctx, id, receipt) != nil {
		t.Fatal("renewal failed")
	}
	server.FastForward(2 * time.Second)
	if token, err := q.Claim(ctx, &body, check); token != "" || err != nil {
		t.Fatal("early claim", token, err)
	}
	if err := q.Renew(ctx, id, receipt); err != nil {
		t.Fatal(err)
	}
	server.FastForward(48 * time.Hour)
	due()
	next, err := q.Claim(ctx, &body, check)
	if err != nil || next == "" || next == receipt || body.Value != 1 {
		t.Fatal("lost durable body", err)
	}
	if !errors.Is(q.Renew(ctx, id, receipt), db.ErrDelivery) || !errors.Is(q.Settle(ctx, id, receipt, body, 0), db.ErrDelivery) {
		t.Fatal("accepted stale receipt")
	}
	body.Value++
	if err := q.Settle(ctx, id, next, body, time.Hour); err != nil {
		t.Fatal(err)
	}
	server.FastForward(72 * time.Hour)
	due()
	last, err := q.Claim(ctx, &body, check)
	if err != nil || last == "" || body.Value != 2 {
		t.Fatal("retry", body, err)
	}
	if err := q.Settle(ctx, id, last, nil, 0); err != nil || len(server.Keys()) != 0 {
		t.Fatal("settle", err, server.Keys())
	}
	if q.Enqueue(ctx, id, body, time.Second) != nil {
		t.Fatal("transient")
	}
	token, err := q.Claim(ctx, &body, check)
	if err != nil || token == "" {
		t.Fatal(err)
	}
	server.FastForward(2 * time.Second)
	if !errors.Is(q.Renew(ctx, id, token), db.ErrDelivery) {
		t.Fatal("renewed expired body")
	}
}

func TestScheduledExpiry(t *testing.T) {
	ctx := t.Context()
	server := miniredis.RunT(t)
	cache := redis.NewClient(&redis.Options{Addr: server.Addr()})
	defer func() { _ = cache.Close() }()
	q := db.DeliveryQueue{Cache: cache, Prefix: "trace", ScheduleTTL: time.Hour}
	id := uuid.NewString()
	at := time.Now()
	if err := q.Schedule(ctx, id, "old", at); err != nil {
		t.Fatal(err)
	}
	server.FastForward(50 * time.Minute)
	if err := q.Schedule(ctx, id, "new", at); err != nil {
		t.Fatal(err)
	}
	server.FastForward(11 * time.Minute)
	var v string
	if token, err := q.Claim(ctx, &v, func(string) bool { return true }); err != nil || token != "" || v != "" || len(server.Keys()) > 0 {
		t.Fatal(token, err, v, server.Keys())
	}
	for _, ttl := range []time.Duration{-time.Second, time.Nanosecond} {
		q.ScheduleTTL = ttl
		if !errors.Is(q.Schedule(ctx, id, "bad", at), db.ErrDelivery) {
			t.Fatal("accepted ttl", ttl)
		}
	}
}
