package repo_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/provider/repo"
)

func TestTriggerSubscriptionAccess(t *testing.T) {
	ctx, db := t.Context(), pgtest.Open(t)
	s := repo.Store{Pool: db}
	sc := domain.Scope{Tenant: uuid.NewString(), Account: uuid.NewString()}
	owner := uuid.NewString()
	id, _ := domain.ParseID("org/trigger/example")
	private, shared, public := uuid.NewString(), uuid.NewString(), uuid.NewString()
	for sub, visibility := range map[string]string{private: "only_me", shared: "partial_members", public: "all_team_members"} {
		pgtest.Exec(t, db, `INSERT INTO trigger_subscriptions(id,name,tenant_id,user_id,provider_id,endpoint_id,credential_type,credentials,parameters,properties,expires_at,credential_expires_at,visibility)
  VALUES($1,$2,$3,$4,$5,$6,'api-key','{"key":"sealed"}','{"size":1}','{}',-1,-1,$7)`, sub, visibility, sc.Tenant, owner, id.String(), sub, visibility)
	}
	grant := func(typ, user string) {
		pgtest.Exec(t, db, `INSERT INTO credential_permissions(credential_id,credential_type,account_id,tenant_id) VALUES($1,$2,$3,$4)`, shared, typ, user, sc.Tenant)
	}
	grant("builtin_tool_provider", sc.Account)
	grant("trigger_subscription", uuid.NewString())
	app := uuid.NewString()
	for _, node := range []string{"a", "b"} {
		pgtest.Exec(t, db, `INSERT INTO workflow_plugin_triggers(app_id,node_id,tenant_id,provider_id,event_name,subscription_id) VALUES($1,$2,$3,$4,'event',$5)`, app, node, sc.Tenant, id.String(), public)
	}
	rows, err := s.TriggerSubscriptions(ctx, sc, id, "")
	if err != nil || len(rows) != 1 || rows[0].ID != public || rows[0].Workflows != 1 || rows[0].Parameters["size"] != json.Number("1") {
		t.Fatal(rows, err)
	}
	grant("trigger_subscription", sc.Account)
	rows, err = s.TriggerSubscriptions(ctx, sc, domain.ID{}, shared)
	if err != nil || len(rows) != 1 || rows[0].ID != shared || rows[0].Owner != owner {
		t.Fatal(rows, err)
	}
	other, _ := domain.ParseID("org/other/other")
	for _, tc := range []struct {
		s   domain.Scope
		p   domain.ID
		sub string
	}{
		{sc, id, private}, {sc, other, public}, {domain.Scope{Tenant: uuid.NewString(), Account: owner}, id, public},
	} {
		rows, err = s.TriggerSubscriptions(ctx, tc.s, tc.p, tc.sub)
		if err != nil || len(rows) != 0 {
			t.Fatal(tc, rows, err)
		}
	}
	sc.Account = owner
	if rows, err = s.TriggerSubscriptions(ctx, sc, id, ""); err != nil || len(rows) != 3 {
		t.Fatal(rows, err)
	}
}

func TestTriggerDraftAccess(t *testing.T) {
	ctx := t.Context()
	server := miniredis.RunT(t)
	cache := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = cache.Close() })
	s := repo.Store{Cache: cache, Prefix: "test"}
	sc := domain.Scope{Tenant: uuid.NewString(), Account: uuid.NewString()}
	id, _ := domain.ParseID("org/trigger/example")
	key := uuid.NewString()
	save := func(endpoint string) {
		data, _ := json.Marshal(domain.Object{"id": key, "tenant_id": sc.Tenant, "user_id": sc.Account, "provider_id": id.String(), "endpoint_id": endpoint,
			"credentials": domain.Object{"key": "draft"}, "properties": domain.Object{}, "parameters": domain.Object{}, "credential_type": "api-key", "expires_at": -1, "credential_expires_at": -1})
		if err := cache.Set(ctx, "test:trigger:subscription:builder:"+key, data, 30*time.Minute).Err(); err != nil {
			t.Fatal(err)
		}
	}
	save(key)
	draft, err := s.TriggerDraft(ctx, sc, id, key)
	if err != nil || draft == nil || draft.Credentials["key"] != "draft" || draft.Expires != -1 {
		t.Fatal(err)
	}
	other := sc
	other.Account = uuid.NewString()
	if _, err = s.TriggerDraft(ctx, other, id, key); !errors.Is(err, domain.ErrMissing) {
		t.Fatal(err)
	}
	save(uuid.NewString())
	if _, err = s.TriggerDraft(ctx, sc, id, key); !errors.Is(err, domain.ErrMissing) {
		t.Fatal(err)
	}
	server.FastForward(31 * time.Minute)
	if d, err := s.TriggerDraft(ctx, sc, id, key); err != nil || d != nil {
		t.Fatal(d, err)
	}
}

func TestTriggerDraftLifecycle(t *testing.T) {
	ctx := t.Context()
	server := miniredis.RunT(t)
	cache := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = cache.Close() })
	s := repo.Store{Cache: cache, Prefix: "unit"}
	sc := domain.Scope{Tenant: uuid.NewString(), Account: uuid.NewString()}
	id, _ := domain.ParseID("org/trigger/example")
	key := uuid.NewString()
	d := domain.TriggerDraft{ID: key, Tenant: sc.Tenant, Owner: sc.Account, Endpoint: key, Provider: id.String(), Credentials: domain.Credentials{}, Parameters: domain.Object{}, Properties: domain.Credentials{}}
	if err := s.CreateTriggerDraft(ctx, sc, id, d); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateTriggerDraft(ctx, sc, id, d); !errors.Is(err, domain.ErrCredentialChanged) {
		t.Fatal(err)
	}
	server.FastForward(29 * time.Minute)
	var wg sync.WaitGroup
	name := "test"
	for _, edit := range []domain.TriggerPatch{{Name: &name}, {Credentials: domain.Credentials{"key": "input"}}, {Parameters: domain.Object{"one": true}}} {
		wg.Go(func() {
			if err := s.EditTriggerDraft(ctx, sc, id, key, edit, false, nil); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	server.FastForward(2 * time.Minute)
	check := func(ctx context.Context, draft domain.TriggerDraft) error {
		if draft.Name == nil || *draft.Name != name || draft.Credentials["key"] != "input" || draft.Parameters["one"] != true {
			return domain.ErrInvalid
		}
		return nil
	}
	failed := errors.New("rejected")
	if err := s.EditTriggerDraft(ctx, sc, id, key, domain.TriggerPatch{}, true, func(context.Context, domain.TriggerDraft) error { return failed }); !errors.Is(err, failed) {
		t.Fatal(err)
	}
	if err := s.EditTriggerDraft(ctx, sc, id, key, domain.TriggerPatch{}, true, check); err != nil {
		t.Fatal(err)
	}
	if err := s.EditTriggerDraft(ctx, sc, id, key, domain.TriggerPatch{}, false, check); !errors.Is(err, domain.ErrMissing) {
		t.Fatal(err)
	}
	if len(server.Keys()) != 0 {
		t.Fatal(server.Keys())
	}
}

func TestTriggerValidationLogConcurrency(t *testing.T) {
	ctx := t.Context()
	server := miniredis.RunT(t)
	cache := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = cache.Close() })
	s := repo.Store{Cache: cache, Prefix: "unit"}
	sc := domain.Scope{Tenant: uuid.NewString(), Account: uuid.NewString()}
	id, _ := domain.ParseID("org/test/demo")
	key := uuid.NewString()
	d := domain.TriggerDraft{ID: key, Endpoint: key, Owner: sc.Account, Tenant: sc.Tenant, Provider: id.String(), Parameters: domain.Object{}, Properties: domain.Credentials{}, Credentials: domain.Credentials{}}
	if err := s.CreateTriggerDraft(ctx, sc, id, d); err != nil {
		t.Fatal(err)
	}
	server.FastForward(28 * time.Minute)
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			if err := s.AppendTriggerLog(ctx, domain.TriggerLog{ID: uuid.NewString(), Endpoint: key}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	logs, err := s.TriggerLogs(ctx, sc, id, key)
	if err != nil || len(logs) != 10 {
		t.Fatal(len(logs), err)
	}
	seen := map[string]bool{}
	for _, log := range logs {
		if seen[log.ID] || log.Endpoint != key {
			t.Fatal(log)
		}
		seen[log.ID] = true
	}
	server.FastForward(3 * time.Minute)
	if _, err := s.TriggerLogs(ctx, sc, id, key); !errors.Is(err, domain.ErrSubscriptionNotFound) {
		t.Fatal(err)
	}
}
