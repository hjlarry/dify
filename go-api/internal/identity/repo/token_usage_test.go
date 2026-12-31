package repo

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/redis/go-redis/v9"
)

func TestLegacyTokenUsage(t *testing.T) {
	db := pgtest.Open(t)
	ctx := t.Context()
	cache := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: cache.Addr()})
	defer func() { _ = client.Close() }()
	s := NewSessions(client, "app")
	prefix := "app:api_token_active:"
	const stamp = "2026-07-01T03:04:05.000123"
	const later = "2026-07-01T04:04:05.000123"
	pgtest.Exec(t, db, `INSERT INTO api_tokens(type,token,last_used_at) VALUES
        ('dataset','shared:key',NULL),('app','shared:key',NULL),
        ('app','current',$1::text::timestamp),('app','recent',NULL)`, later)
	put := func(key, value string) {
		t.Helper()
		if err := client.Set(ctx, key, value, time.Hour).Err(); err != nil {
			t.Fatal(err)
		}
	}
	check := func(scope, token, expected string) {
		t.Helper()
		var used string
		if err := db.QueryRow(ctx, `SELECT coalesce(to_char(last_used_at,'YYYY-MM-DD"T"HH24:MI:SS.US'),'') FROM api_tokens WHERE type=$1 AND token=$2`, scope, token).Scan(&used); err != nil || used != expected {
			t.Fatal(scope, used, expected, err)
		}
	}
	for k, v := range map[string]string{"dataset:shared:key": stamp, "app:current": stamp, "bad-key": stamp, "app:recent": "invalid", "None:recent": stamp, "dataset:deleted": stamp} {
		put(prefix+k, v)
	}
	other := "app2:api_token_active:app:shared:key"
	put(other, stamp)
	if err := s.FlushTokenUsage(ctx, db); err != nil {
		t.Fatal(err)
	}
	if len(cache.Keys()) != 1 || !cache.Exists(other) {
		t.Fatal("unexpected remaining keys")
	}
	check("dataset", "shared:key", stamp)
	check("app", "shared:key", "")
	check("app", "current", later)
	check("app", "recent", "")

	key := prefix + "app:recent"
	put(key, stamp)
	fail := errors.New("write failed")
	err := s.flushUsageBatch(ctx, prefix, []string{key}, func(context.Context, []byte) error { return fail })
	if !errors.Is(err, fail) || !cache.Exists(key) {
		t.Fatal("lost uncommitted usage", err)
	}
	err = s.flushUsageBatch(ctx, prefix, []string{key}, func(ctx context.Context, body []byte) error {
		put(key, "2026-07-01T12:04:05.000123+08:00")
		return sqlc.New(db).FlushTokenUsage(ctx, body)
	})
	if err != nil || !cache.Exists(key) {
		t.Fatal("lost concurrent update", err)
	}
	check("app", "recent", stamp)
	if err = s.FlushTokenUsage(ctx, db); err != nil || cache.Exists(key) {
		t.Fatal("replay failed", err)
	}
	check("app", "recent", later)
}
