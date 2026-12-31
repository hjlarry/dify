package repo_test

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/identity/repo"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestProviderApplicationIsolation(t *testing.T) {
	db := pgtest.Open(t)
	s := repo.New(db, t.TempDir())
	ctx := t.Context()
	if _, err := s.ProviderApplication(ctx, "missing"); !errors.Is(err, domain.ErrProviderClient) {
		t.Fatal(err)
	}
	const add = `insert into oauth_provider_apps(id,client_id,client_secret,app_icon,app_label,redirect_uris) values(gen_random_uuid(),'id','secret','icon','{"en-US":"Demo"}','["https://client.example/callback"]')`
	pgtest.Exec(t, db, add)
	if app, err := s.ProviderApplication(ctx, "id"); err != nil || app.Label["en-US"] != "Demo" || app.Redirects[0] != "https://client.example/callback" || app.Auto {
		t.Fatal("unexpected application", err)
	}
	pgtest.Exec(t, db, add)
	if _, err := s.ProviderApplication(ctx, "id"); !errors.Is(err, domain.ErrUnavailable) {
		t.Fatal("ambiguous client", err)
	}
	if _, err := s.ProviderAccount(ctx, uuid.NewString()); !errors.Is(err, domain.ErrProviderAccess) {
		t.Fatal(err)
	}
}

func TestConsoleProviderGrants(t *testing.T) {
	r := miniredis.RunT(t)
	db := redis.NewClient(&redis.Options{Addr: r.Addr()})
	t.Cleanup(func() { _ = db.Close() })
	s := repo.NewSessions(db, "v1")
	ctx := t.Context()
	account := uuid.NewString()
	const client = "test"
	code, err := s.IssueProviderCode(ctx, client, account)
	if err != nil || r.TTL("v1:oauth_provider:test:authorization_code:"+code) != 10*time.Minute {
		t.Fatal(err)
	}
	if _, err = s.ExchangeProviderCode(ctx, "other", code); !errors.Is(err, domain.ErrProviderCode) {
		t.Fatal(err)
	}
	tokens := make(chan domain.ProviderTokens, 16)
	var wg sync.WaitGroup
	for range cap(tokens) {
		wg.Go(func() {
			pair, err := s.ExchangeProviderCode(ctx, client, code)
			if err == nil {
				tokens <- pair
			} else if !errors.Is(err, domain.ErrProviderCode) {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	close(tokens)
	if len(tokens) != 1 {
		t.Fatal("successful redemptions", len(tokens))
	}
	pair := <-tokens
	if pair.TokenType != "Bearer" || pair.ExpiresIn != 43200 || pair.Access == pair.Refresh || uuid.Validate(pair.Access) != nil || uuid.Validate(pair.Refresh) != nil {
		t.Fatal("token response")
	}
	if _, err = s.ResolveProviderAccess(ctx, "other", pair.Access); !errors.Is(err, domain.ErrProviderAccess) {
		t.Fatal(err)
	}
	if _, err = s.RefreshProviderAccess(ctx, "other", pair.Refresh); !errors.Is(err, domain.ErrProviderRefresh) {
		t.Fatal(err)
	}
	if id, err := s.ResolveProviderAccess(ctx, client, pair.Access); err != nil || id != account {
		t.Fatal(err)
	}
	short, err := s.IssueProviderCode(ctx, client, account)
	if err != nil {
		t.Fatal(err)
	}
	r.FastForward(10 * time.Minute)
	if _, err = s.ExchangeProviderCode(ctx, client, short); !errors.Is(err, domain.ErrProviderCode) {
		t.Fatal(err)
	}
	r.FastForward(12*time.Hour - 10*time.Minute)
	if _, err = s.ResolveProviderAccess(ctx, client, pair.Access); !errors.Is(err, domain.ErrProviderAccess) {
		t.Fatal(err)
	}
	next, err := s.RefreshProviderAccess(ctx, client, pair.Refresh)
	if err != nil || next.Access == pair.Access || next.Refresh != pair.Refresh {
		t.Fatal("unexpected refresh result", err)
	}
	if r.TTL("v1:oauth_provider:test:access_token:"+next.Access) != 12*time.Hour || r.TTL("v1:oauth_provider:test:refresh_token:"+pair.Refresh) != 30*24*time.Hour-12*time.Hour {
		t.Fatal("grant lifetime changed")
	}
	r.FastForward(30*24*time.Hour - 12*time.Hour)
	if _, err = s.RefreshProviderAccess(ctx, client, pair.Refresh); !errors.Is(err, domain.ErrProviderRefresh) {
		t.Fatal(err)
	}
}
