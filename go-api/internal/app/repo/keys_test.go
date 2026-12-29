package repo_test

import (
	"errors"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestDeleteAppKeyCommit(t *testing.T) {
	s, sc := fixture(t)
	ctx := t.Context()
	sc.App = uuid.NewString()
	pgtest.Exec(t, s.Pool, `INSERT INTO apps(id,tenant_id,name,mode,enable_api,enable_site) VALUES($1,$2,'A','chat',true,true)`, sc.App, sc.Tenant)
	key, err := s.CreateKey(ctx, sc)
	if err != nil {
		t.Fatal(err)
	}
	m := miniredis.RunT(t)
	s.Cache = redis.NewClient(&redis.Options{Addr: m.Addr()})
	t.Cleanup(func() { s.Cache.Close() })
	s.Prefix = "test"
	raw := "api_token:app:" + key.Token
	index := "test:tenant_tokens:" + sc.Tenant
	m.Set("test:"+raw, "cached")
	m.Set(raw, "other")
	if _, err := m.SAdd(index, raw, "other"); err != nil {
		t.Fatal(err)
	}
	other := sc
	other.Tenant = uuid.NewString()
	if err := s.DeleteKey(ctx, other, key.ID); !errors.Is(err, domain.ErrMissing) || !m.Exists("test:"+raw) {
		t.Fatal(err)
	}
	if err := s.DeleteKey(ctx, sc, key.ID); err != nil {
		t.Fatal(err)
	}
	members, err := m.Members(index)
	if err != nil || len(members) != 1 || members[0] != "other" || m.Exists("test:"+raw) || !m.Exists(raw) {
		t.Fatal("cache eviction mismatch", err)
	}
	if err := s.DeleteKey(ctx, sc, key.ID); !errors.Is(err, domain.ErrKeyMissing) {
		t.Fatal(err)
	}
}
