package repo_test

import (
	"errors"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/provider/repo"
)

func TestOAuthAttemptAndToolGrant(t *testing.T) {
	ctx := t.Context()
	server := miniredis.RunT(t)
	cache := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = cache.Close() })
	s := repo.Store{Pool: pgtest.Open(t), Cache: cache, Prefix: "test"}
	sc := domain.Scope{Tenant: uuid.NewString(), Account: uuid.NewString()}
	id, _ := domain.ParseID("langgenius/demo/demo")
	state := domain.OAuthAttempt{Tenant: sc.Tenant, Actor: sc.Account, Plugin: id.Plugin, Provider: id.Name, Flow: "tool", Visibility: "only_me"}
	nonce, err := s.SaveOAuthAttempt(ctx, state)
	if err != nil {
		t.Fatal(err)
	}
	results := make(chan error, 14)
	for range cap(results) {
		go func() {
			attempt, err := s.TakeOAuthAttempt(ctx, nonce)
			if err == nil && attempt != state {
				t.Error("attempt changed")
			}
			results <- err
		}()
	}
	won := 0
	for range cap(results) {
		if err := <-results; err == nil {
			won++
		} else if !errors.Is(err, domain.ErrOAuthContext) {
			t.Fatal(err)
		}
	}
	if won != 1 {
		t.Fatal(won)
	}
	nonce, err = s.SaveOAuthAttempt(ctx, state)
	if err != nil {
		t.Fatal(err)
	}
	server.FastForward(domain.OAuthTTL)
	if _, err := s.TakeOAuthAttempt(ctx, nonce); !errors.Is(err, domain.ErrOAuthContext) {
		t.Fatal("expired attempt survived")
	}
	foreign := uuid.NewString()
	if err := cache.Set(ctx, "test:oauth_proxy_context:"+foreign, `{"tenant_id":"`+sc.Tenant+`","user_id":"`+sc.Account+`","purpose":"end_user_connection"}`, domain.OAuthTTL).Err(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.TakeOAuthAttempt(ctx, foreign); !errors.Is(err, domain.ErrOAuthContext) {
		t.Fatal("personal attempt accepted by workspace callback")
	}
	for _, name := range []string{"AUTH 1", "AUTH 2"} {
		key, err := s.CreateOAuthTool(ctx, sc, id, "encrypted", "only_me", 4321666222)
		if err != nil {
			t.Fatal(err)
		}
		rows, err := s.ToolCredentials(ctx, sc, id, key)
		if err != nil || len(rows) != 1 || rows[0].ExpiresAt != 4321666222 || rows[0].Name != name || rows[0].Kind != "oauth2" || rows[0].Visibility != "only_me" {
			t.Fatal("invalid OAuth record", err)
		}
	}
}

func TestMCPAttempt(t *testing.T) {
	ctx := t.Context()
	server := miniredis.RunT(t)
	cache := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = cache.Close() })
	s := repo.Store{Cache: cache, Prefix: "test"}
	state := domain.MCPAttempt{Tenant: uuid.NewString(), Actor: uuid.NewString(), Provider: uuid.NewString(), Verifier: "proof", Redirect: "/callback", Revision: 1}
	state.Metadata.Token = "https://issuer.example.org/token"
	const key = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	if err := s.SaveMCPAttempt(ctx, key, state); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveMCPAttempt(ctx, key, state); !errors.Is(err, domain.ErrOAuthContext) {
		t.Fatal("duplicate", err)
	}
	if server.TTL("test:oauth_state:"+key) != domain.OAuthTTL {
		t.Fatal("expiry")
	}
	results := make(chan error, 14)
	for range cap(results) {
		go func() {
			found, err := s.TakeMCPAttempt(ctx, key)
			if err == nil && found != state {
				err = errors.New("different state")
			}
			results <- err
		}()
	}
	n := 0
	for range cap(results) {
		if err := <-results; err == nil {
			n++
		} else if !errors.Is(err, domain.ErrOAuthContext) {
			t.Fatal(err)
		}
	}
	if n != 1 {
		t.Fatal("concurrent consumers", n)
	}
	if err := s.SaveMCPAttempt(ctx, key, state); err != nil {
		t.Fatal(err)
	}
	server.FastForward(domain.OAuthTTL)
	if _, err := s.TakeMCPAttempt(ctx, key); !errors.Is(err, domain.ErrOAuthContext) {
		t.Fatal("expired attempt")
	}
}
