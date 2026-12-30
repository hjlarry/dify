package main

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/cmd/internal/backend"
	"github.com/langgenius/dify/go-api/internal/identity/consoletest"
	"github.com/langgenius/dify/go-api/internal/knowledge"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestScheduledRetention(t *testing.T) {
	ctx := t.Context()
	c := consoletest.New(t, config.Config{})
	knowledgeService := knowledge.Register(c.Mux, c.Storage, c.Auth, c.Required, knowledge.Dependencies{})
	defer knowledgeService.Close()
	pool := c.Storage.PG
	cutoff := time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)
	exec := func(sql string, args ...any) { t.Helper(); pgtest.Exec(t, pool, sql, args...) }
	exec(`INSERT INTO oauth_access_tokens(id,subject_email,client_id,device_label,prefix,expires_at,revoked_at)
 SELECT gen_random_uuid(),'viewer@test.dev','cli','old','old',$1::timestamptz-interval '2 days',NULL FROM generate_series(1,1003)`, cutoff)
	exec(`INSERT INTO oauth_access_tokens(id,subject_email,client_id,device_label,prefix,expires_at,revoked_at)
 VALUES(gen_random_uuid(),'a@test.dev','cli','revoked','old',$1::timestamptz+interval '1 day',$1::timestamptz-interval '1 second'),
 (gen_random_uuid(),'a@test.dev','cli','fresh revoke','keep',$1::timestamptz-interval '2 days',$1::timestamptz),
 (gen_random_uuid(),'a@test.dev','cli','live','keep',$1::timestamptz+interval '1 day',NULL),
 (gen_random_uuid(),'a@test.dev','cli','boundary','keep',$1::timestamptz,NULL)`, cutoff)
	exec(`INSERT INTO embeddings(id,hash,embedding,created_at) SELECT gen_random_uuid(),md5(i::text),'opaque'::bytea,
 $1::timestamp+i*interval '1 second' FROM generate_series(-220,1) i`, cutoff)
	var b backend.Backend
	b.Knowledge, b.Console.Auth = knowledgeService, c.Auth
	for range 2 {
		if err := b.Console.Auth.Accounts.PruneOAuthSessions(ctx, cutoff); err != nil {
			t.Fatal(err)
		}
		if err := b.Knowledge.Store.PruneLegacyEmbeddings(ctx, cutoff); err != nil {
			t.Fatal(err)
		}
	}
	var ok bool
	err := pool.QueryRow(ctx, `SELECT (SELECT count(*)=3 AND bool_and(prefix='keep') FROM oauth_access_tokens)
 AND (SELECT count(*)=2 AND min(created_at)=$1::timestamp FROM embeddings)`, cutoff).Scan(&ok)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
}

func TestActivityHandoff(t *testing.T) {
	t.Setenv("ENABLE_TRIGGER_PROVIDER_REFRESH_TASK", "false")
	t.Setenv("ENABLE_CONVERSATION_CLEANUP_TASK", "false")
	t.Setenv("ENABLE_CLEAN_OAUTH_ACCESS_TOKENS_TASK", "false")
	t.Setenv("ENABLE_CLEAN_EMBEDDING_CACHE_TASK", "false")
	t.Setenv("ENABLE_API_TOKEN_LAST_USED_UPDATE_TASK", "true")
	t.Setenv("API_TOKEN_LAST_USED_UPDATE_INTERVAL", "30")
	c := consoletest.New(t, config.Config{})
	cfg := c.Auth.Config
	cfg.RedisPrefix = "handoff"
	b := &backend.Backend{Storage: c.Storage}
	pgtest.Exec(t, b.Storage.PG, "INSERT INTO api_tokens(type,token) VALUES('app','sample')")
	key := "handoff:api_token_active:app:sample"
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := b.Storage.Redis.Set(ctx, key, "2026-12-30T23:55:09", time.Hour).Err(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- runMaintenance(ctx, b, cfg, 1, slog.Default()) }()
	for {
		n, err := b.Storage.Redis.Exists(ctx, key).Result()
		if err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			break
		}
		select {
		case err := <-done:
			t.Fatal("maintenance stopped before handoff", err)
		case <-time.After(10 * time.Millisecond):
		}
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	var ok bool
	if err := b.Storage.PG.QueryRow(t.Context(), "SELECT last_used_at='2026-12-30T23:55:09' FROM api_tokens WHERE token='sample'").Scan(&ok); err != nil || !ok {
		t.Fatal(err, ok)
	}
}
