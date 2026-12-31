package repo_test

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/identity/repo"
)

func TestLoginChallenge(t *testing.T) {
	r := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: r.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	exerciseLoginChallenge(t, client)
}

func exerciseLoginChallenge(t *testing.T, client *redis.Client) {
	ctx := t.Context()
	s := repo.NewSessions(client, "test")
	const email = "login@example.org"
	const code = "010234"
	key := fmt.Sprintf("test:email_code_login:challenge:{%x}", sha256.Sum256([]byte(email)))
	issue := func() string {
		t.Helper()
		token := uuid.NewString()
		if err := s.CreateLoginChallenge(ctx, domain.EmailToken{Email: strings.ToUpper(email), Token: token, Code: code}, 2, time.Minute, nil); err != nil {
			t.Fatal(err)
		}
		return token
	}
	check := func(token, submit string, want error) {
		t.Helper()
		if err := s.VerifyLoginChallenge(ctx, email, token, submit, 2); !errors.Is(err, want) {
			t.Fatalf("got %v expected %v", err, want)
		}
	}
	old := issue()
	token := issue()
	legacy := uuid.NewString()
	stale := "test:email_code_login:token:" + legacy
	raw := `{"token_type":"email_code_login","email":"LOGIN@example.org","code":"010234"}`
	if err := client.Set(ctx, stale, raw, time.Minute).Err(); err != nil {
		t.Fatal(err)
	}
	check(old, code, domain.ErrEmailToken)
	check(legacy, code, domain.ErrEmailToken)
	check(token, "000000", domain.ErrEmailCode)
	check(token, "000001", domain.ErrEmailCode)
	check(token, code, domain.ErrEmailToken)
	check(legacy, code, domain.ErrEmailToken)
	if ttl := client.TTL(ctx, key).Val(); ttl <= 0 || ttl > time.Minute {
		t.Fatal(ttl)
	}
	token = issue()
	const attempts = 12
	results := make(chan error, attempts)
	for range attempts {
		go func() { results <- s.VerifyLoginChallenge(ctx, email, token, code, 2) }()
	}
	accepted := 0
	for range attempts {
		err := <-results
		if err == nil {
			accepted++
		} else if !errors.Is(err, domain.ErrEmailToken) {
			t.Error(err)
		}
	}
	if accepted != 1 {
		t.Fatal(accepted)
	}
	data := client.Get(ctx, key).Val()
	if !strings.Contains(data, "consumed") || strings.Contains(data, code) || strings.Contains(data, token) || strings.Contains(data, email) {
		t.Fatal("wrong terminal record")
	}
	check(legacy, code, domain.ErrEmailToken)
	client.Set(ctx, key, "{invalid", time.Minute)
	check(legacy, code, domain.ErrEmailToken)
	client.Del(ctx, key)
	if err := s.VerifyLoginChallenge(ctx, "other@example.org", legacy, code, 2); !errors.Is(err, domain.ErrEmailMismatch) {
		t.Fatal(err)
	}
	check(legacy, "123456", domain.ErrEmailCode)
	check(legacy, code, nil)
	check(legacy, code, domain.ErrEmailToken)
	client.Set(ctx, stale, strings.Replace(raw, "{", `{"challenge_version":2,`, 1), time.Minute)
	check(legacy, code, domain.ErrEmailToken)
}
