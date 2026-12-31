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
	t.Cleanup(func() { _ = cache.Close() })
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

func TestTriggerRenewalLease(t *testing.T) {
	ctx, db := t.Context(), pgtest.Open(t)
	server := miniredis.RunT(t)
	cache := redis.NewClient(&redis.Options{Addr: server.Addr()})
	defer func() { _ = cache.Close() }()
	s := repo.Store{Pool: db, Cache: cache, Prefix: "case"}
	sc := domain.Scope{Tenant: uuid.NewString(), Account: uuid.NewString()}
	create := func(id string, cred, exp int32, scope domain.Scope) {
		t.Helper()
		row := domain.TriggerSubscription{ID: id, Name: id, Tenant: scope.Tenant, Owner: scope.Account, Provider: "org/test/demo", Endpoint: id,
			Kind: "oauth2", Credentials: `{"token":"sealed"}`, Properties: "{}", Parameters: domain.Object{"n": 7}, Expires: exp, CredentialExpires: cred}
		if err := s.CreateTriggerSubscription(ctx, scope, row); err != nil {
			t.Fatal(err)
		}
	}
	id := "00000000-0000-4000-8000-000000000001"
	create(id, 1000, -1, sc)
	create("00000000-0000-4000-8000-000000000002", -1, -1, sc)
	create("00000000-0000-4000-8000-000000000003", 1001, 2001, sc)
	other := domain.Scope{Tenant: uuid.NewString(), Account: uuid.NewString()}
	create("00000000-0000-4000-8000-000000000004", -1, 2000, other)
	ref := domain.TriggerRef{Tenant: sc.Tenant, ID: id}
	page, err := s.DueTriggers(ctx, 1000, 2000, "", 1)
	if err != nil || len(page) != 1 || page[0] != ref {
		t.Fatal(page, err)
	}
	suffix := ref.Tenant + "_" + id
	reserved := "case:trigger_provider_refresh_lock:" + suffix
	lock := "case:trigger_subscription_update_lock:" + suffix
	set := func(k, v string) {
		if err := cache.Set(ctx, k, v, time.Hour).Err(); err != nil {
			t.Fatal(err)
		}
	}
	set(reserved, "1")
	if err = s.RenewTrigger(ctx, ref, func(context.Context, domain.TriggerRenewal) error { t.Fatal("ignored old publisher"); return nil }); err != nil {
		t.Fatal(err)
	}
	server.Del(reserved)
	stale := "case:trigger_credentials:tenant_id:" + ref.Tenant + ":provider_id:org/test/demo:credential_id:" + id + ":snapshot"
	set(stale, "old")
	err = s.RenewTrigger(ctx, ref, func(ctx context.Context, r domain.TriggerRenewal) error {
		if _, err := r.Load(ctx); err != nil {
			return err
		}
		if err := s.RenewTrigger(ctx, ref, func(context.Context, domain.TriggerRenewal) error { t.Fatal("duplicate renewal"); return nil }); err != nil {
			return err
		}
		pgtest.Exec(t, db, `UPDATE trigger_subscriptions SET name='edited',parameters='{"n":42}' WHERE id=$1`, id)
		if err := r.SaveCredentials(ctx, `{"token":"rotated"}`, 3000); err != nil {
			return err
		}
		if server.Exists(stale) {
			t.Fatal("old credential still cached")
		}
		renewed, err := r.Load(ctx)
		if err != nil || renewed.Credentials != `{"token":"rotated"}` || renewed.CredentialExpires != 3000 || fmt.Sprint(renewed.Parameters["n"]) != "42" {
			t.Fatal("wrong credential", err)
		}
		pgtest.Exec(t, db, "UPDATE trigger_subscriptions SET properties='{\"k\":1}' WHERE id=$1", id)
		if err = r.SaveProperties(ctx, "{}", 5000); !errors.Is(err, domain.ErrSubscriptionChanged) {
			t.Fatal("overwrote edit", err)
		}
		if _, err = r.Load(ctx); err != nil {
			return err
		}
		pgtest.Exec(t, db, "UPDATE trigger_subscriptions SET name='kept' WHERE id=$1", id)
		return r.SaveProperties(ctx, `{"k":2}`, 4000)
	})
	if err != nil {
		t.Fatal(err)
	}
	page, err = s.DueTriggers(ctx, 1000, 2000, id, 10)
	if err != nil || len(page) != 1 || page[0].Tenant != other.Tenant {
		t.Fatal(page, err)
	}
	for _, key := range []string{lock, reserved} {
		err = s.RenewTrigger(ctx, ref, func(ctx context.Context, r domain.TriggerRenewal) error {
			if _, err := r.Load(ctx); err != nil {
				return err
			}
			set(key, "replacement")
			return r.SaveCredentials(ctx, "{}", 0)
		})
		if !errors.Is(err, domain.ErrSubscriptionChanged) || cache.Get(ctx, key).Val() != "replacement" {
			t.Fatal("lost lease", err)
		}
		server.Del(key)
	}
	var ok bool
	if err = db.QueryRow(ctx, `SELECT name='kept' AND expires_at=4000 AND properties->>'k'='2' AND credential_expires_at=3000 AND credentials->>'token'='rotated' FROM trigger_subscriptions WHERE id=$1`, id).Scan(&ok); err != nil || !ok {
		t.Fatal("renewal state", err)
	}
}
