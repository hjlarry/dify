package db_test

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/platform/db"
)

func TestLeaseRenewalAndLoss(t *testing.T) {
	ctx := t.Context()
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	defer func() { _ = client.Close() }()
	if _, err := db.TryLease(ctx, client, "k", 0); err == nil {
		t.Fatal("invalid lease accepted")
	}
	l, err := db.TryLease(ctx, client, "k", 300*time.Millisecond)
	if err != nil || l == nil {
		t.Fatal(err)
	}
	if second, err := db.TryLease(ctx, client, "k", time.Minute); err != nil || second != nil {
		t.Fatal("unexpected owner", err)
	}
	server.FastForward(200 * time.Millisecond)
	deadline := time.Now().Add(2 * time.Second)
	for server.TTL("k") < 300*time.Millisecond {
		if time.Now().After(deadline) {
			t.Fatal("lease was not renewed")
		}
		time.Sleep(10 * time.Millisecond)
	}
	server.FastForward(time.Second)
	next, err := db.TryLease(ctx, client, "k", time.Minute)
	if err != nil || next == nil {
		t.Fatal(err)
	}
	select {
	case <-l.Context.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("no cancellation after loss")
	}
	l.Release()
	if !next.Renew() {
		t.Fatal("released another owner")
	}
	next.Release()
	if server.Exists("k") {
		t.Fatal("key retained")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if lock, err := db.TryLease(canceled, client, "k", time.Minute); err == nil || lock != nil {
		t.Fatal("canceled request acquired lease")
	}
}
