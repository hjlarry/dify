package repo_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/identity/repo"
)

func TestWorkspaceQuotaFence(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	exerciseWorkspaceQuota(t, client)
}

func exerciseWorkspaceQuota(t *testing.T, client *redis.Client) {
	ctx := t.Context()
	const key = "test:workspace:creation:quota"
	session := repo.NewSessions(client, "test")
	err := session.WithWorkspaceQuota(ctx, func(ctx context.Context, verify func(context.Context) error) error {
		if err := verify(ctx); err != nil {
			return err
		}
		if ttl := client.TTL(ctx, key).Val(); ttl < 59*time.Second || ttl > time.Minute {
			t.Fatal(ttl)
		}
		blocked, cancel := context.WithTimeout(ctx, 35*time.Millisecond)
		defer cancel()
		err := session.WithWorkspaceQuota(blocked, func(context.Context, func(context.Context) error) error {
			t.Fatal("admitted concurrent creation")
			return nil
		})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
		if err = client.Set(ctx, key, "next", time.Minute).Err(); err != nil {
			return err
		}
		return verify(ctx)
	})
	if !errors.Is(err, domain.ErrUnavailable) || client.Get(ctx, key).Val() != "next" {
		t.Fatalf("lost lock: %v", err)
	}
	client.Del(ctx, key)
	if err = session.WithWorkspaceQuota(ctx, func(ctx context.Context, verify func(context.Context) error) error { return verify(ctx) }); err != nil || client.Exists(ctx, key).Val() != 0 {
		t.Fatal(err)
	}
}
