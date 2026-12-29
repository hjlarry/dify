package repo_test

import (
	"context"
	"errors"
	"fmt"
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

func TestTriggerSubscriptionWrites(t *testing.T) {
	ctx, db := t.Context(), pgtest.Open(t)
	server := miniredis.RunT(t)
	cache := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { cache.Close() })
	s := repo.Store{Pool: db, Cache: cache, Prefix: "case"}
	sc := domain.Scope{Tenant: uuid.NewString(), Account: uuid.NewString()}
	id, _ := domain.ParseID("org/test/demo")
	makeSub := func(name string) domain.TriggerSubscription {
		key := uuid.NewString()
		return domain.TriggerSubscription{ID: key, Tenant: sc.Tenant, Owner: sc.Account, Provider: id.String(), Name: name, Endpoint: key,
			Kind: "api-key", Credentials: `{"token":"sealed"}`, Properties: "{}", Parameters: domain.Object{"n": 7}, Expires: -1, CredentialExpires: -1}
	}
	sub := makeSub("initial")
	if err := s.CreateTriggerSubscription(ctx, sc, sub); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateTriggerSubscription(ctx, sc, makeSub("initial")); !errors.Is(err, domain.ErrSubscriptionName) {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	rejected := make(chan error, 14)
	for n := range 14 {
		wg.Go(func() {
			if err := s.CreateTriggerSubscription(ctx, sc, makeSub(fmt.Sprint(n))); err != nil {
				rejected <- err
			}
		})
	}
	wg.Wait()
	close(rejected)
	if len(rejected) != 5 {
		t.Fatal("limit", len(rejected))
	}
	for err := range rejected {
		if !errors.Is(err, domain.ErrSubscriptionLimit) {
			t.Fatal(err)
		}
	}
	edit := func(remove bool, fn domain.TriggerMutation) error {
		return s.EditTriggerSubscription(ctx, sc, id, sub.ID, remove, fn)
	}
	if err := edit(false, func(_ context.Context, r *domain.TriggerSubscription, ensure func() error) error {
		if db.Stat().AcquiredConns() != 0 {
			t.Error("database checkout across remote call")
		}
		pgtest.Exec(t, db, `UPDATE trigger_subscriptions SET parameters='{"n":8}' WHERE id=$1`, sub.ID)
		r.Parameters["n"] = 8
		r.Name = "stale"
		return ensure()
	}); !errors.Is(err, domain.ErrSubscriptionChanged) {
		t.Fatal("stale snapshot", err)
	}
	lock := "case:trigger_subscription_update_lock:" + sc.Tenant + "_" + sub.ID
	if err := edit(false, func(_ context.Context, r *domain.TriggerSubscription, ensure func() error) error {
		if err := cache.Set(ctx, lock, "new-owner", time.Minute).Err(); err != nil {
			t.Fatal(err)
		}
		if ensure() == nil {
			t.Fatal("lost lease accepted")
		}
		r.Name = "late"
		return nil
	}); !errors.Is(err, domain.ErrSubscriptionChanged) {
		t.Fatal("lost lease", err)
	}
	if cache.Get(ctx, lock).Val() != "new-owner" {
		t.Fatal("removed another owner's lease")
	}
	cache.Del(ctx, lock)
	alias := "case:trigger_credentials:tenant_id:" + sc.Tenant + ":provider_id:" + id.String() + ":credential_id:" + sub.ID
	cache.Set(ctx, alias, "cached", time.Minute)
	if err := edit(false, func(_ context.Context, r *domain.TriggerSubscription, _ func() error) error {
		if r.Name != "initial" || fmt.Sprint(r.Parameters["n"]) != "8" {
			t.Fatal("stale write succeeded")
		}
		r.Name = "updated"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if cache.Exists(ctx, alias).Val() != 0 {
		t.Fatal("stale credentials cache")
	}
	other := uuid.NewString()
	for _, tenant := range []string{sc.Tenant, other} {
		pgtest.Exec(t, db, `INSERT INTO workflow_plugin_triggers(app_id,node_id,tenant_id,provider_id,event_name,subscription_id) VALUES($1,'x',$2,$3,'event',$4)`, uuid.NewString(), tenant, id.String(), sub.ID)
	}
	if err := edit(true, func(_ context.Context, r *domain.TriggerSubscription, _ func() error) error {
		if r.Name != "updated" {
			t.Error(r.Name)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var remaining int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM workflow_plugin_triggers WHERE subscription_id=$1 AND tenant_id=$2`, sub.ID, other).Scan(&remaining); err != nil || remaining != 1 {
		t.Fatal(remaining, err)
	}
	if err := db.QueryRow(ctx, `SELECT count(*) FROM workflow_plugin_triggers WHERE subscription_id=$1`, sub.ID).Scan(&remaining); err != nil || remaining != 1 {
		t.Fatal(remaining, err)
	}
	if rows, err := s.TriggerSubscriptions(ctx, sc, id, ""); err != nil || len(rows) != 9 {
		t.Fatal(len(rows), err)
	}
}
