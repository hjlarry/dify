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
	t.Cleanup(func() { _ = s.Cache.Close() })
	s.Prefix = "test"
	raw := "api_token:app:" + key.Token
	index := "test:tenant_tokens:" + sc.Tenant
	if err := m.Set("test:"+raw, "cached"); err != nil {
		t.Error(err)
	}
	if err := m.Set(raw, "other"); err != nil {
		t.Error(err)
	}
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

func TestAppAgentKeys(t *testing.T) {
	s, sc := fixture(t)
	ctx := t.Context()
	sc.App, sc.Agent = uuid.NewString(), uuid.NewString()
	snap := uuid.NewString()
	pgtest.Exec(t, s.Pool, `INSERT INTO apps(id,tenant_id,name,mode,enable_api,enable_site) VALUES($1,$2,'A','agent',false,false)`, sc.App, sc.Tenant)
	pgtest.Exec(t, s.Pool, `INSERT INTO agents(id,tenant_id,name,description,app_id,scope,source,role,active_config_snapshot_id)
        VALUES($1,$2,'A','',$3,'roster','imported','',$4)`, sc.Agent, sc.Tenant, sc.App, snap)
	if app, err := s.AgentApplication(ctx, sc.Tenant, sc.Agent); err != nil || app != sc.App {
		t.Fatal(app, err)
	}
	if _, err := s.AgentApplication(ctx, uuid.NewString(), sc.Agent); !errors.Is(err, domain.ErrMissing) {
		t.Fatal(err)
	}
	if _, err := s.CreateKey(ctx, sc); !errors.Is(err, domain.ErrAgentNotPublished) {
		t.Fatal(err)
	}
	pgtest.Exec(t, s.Pool, `INSERT INTO agent_config_revisions(id,tenant_id,agent_id,current_snapshot_id,revision,operation)
        VALUES(gen_random_uuid(),$1,$2,$3,1,'publish_draft')`, sc.Tenant, sc.Agent, snap)
	key, err := s.CreateKey(ctx, sc)
	if err != nil {
		t.Fatal(err)
	}
	other := sc
	other.Agent = uuid.NewString()
	if _, err := s.Keys(ctx, other); !errors.Is(err, domain.ErrMissing) {
		t.Fatal(err)
	}
	if err := s.DeleteKey(ctx, other, key.ID); !errors.Is(err, domain.ErrMissing) {
		t.Fatal(err)
	}
	if keys, err := s.Keys(ctx, sc); err != nil || len(keys) != 1 || keys[0].ID != key.ID {
		t.Fatal(err)
	}
	pgtest.Exec(t, s.Pool, "UPDATE agents SET status='archived' WHERE id=$1", sc.Agent)
	if _, err := s.AgentApplication(ctx, sc.Tenant, sc.Agent); !errors.Is(err, domain.ErrMissing) {
		t.Fatal(err)
	}
	if _, err := s.CreateKey(ctx, sc); !errors.Is(err, domain.ErrAgentNotPublished) {
		t.Fatal(err)
	}
	if err := s.DeleteKey(ctx, sc, key.ID); err != nil {
		t.Fatal(err)
	}
}
