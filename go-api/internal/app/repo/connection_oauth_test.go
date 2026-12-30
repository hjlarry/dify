package repo_test

import (
	"errors"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/app/domain/connection"
	"github.com/langgenius/dify/go-api/internal/app/repo"
)

func TestGuestOAuthAttempt(t *testing.T) {
	server := miniredis.RunT(t)
	db := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { db.Close() })
	s := repo.Store{Cache: db, Prefix: "workspace"}
	ctx := t.Context()
	rev := uuid.NewString()
	a := connection.Attempt{
		Guest:    connection.Guest{Tenant: uuid.NewString(), App: uuid.NewString(), User: uuid.NewString()},
		Provider: "org/demo/search", Callback: "https://web.example/api/connections/oauth/org/demo/search/callback",
		Digest: connection.StateDigest("state"), Target: &connection.Reference{Node: "n", Revision: rev},
		Client:   connection.ClientRef{Configuration: uuid.NewString(), Source: "workspace", Artifact: "org/demo:1.0@artifact", Fingerprint: strings.Repeat("a", 64)},
		Workflow: uuid.NewString(), Revision: rev, Name: "授权",
	}
	key, err := s.SaveGuestOAuth(ctx, a)
	if err != nil || !strings.HasPrefix(key, "end-user.") {
		t.Fatal(key, err)
	}
	for _, k := range server.Keys() {
		if !strings.HasPrefix(k, "workspace:") || server.TTL(k) != 5*time.Minute {
			t.Fatal(k, server.TTL(k))
		}
	}
	if route, err := s.GuestOAuthRoute(ctx, "state", a.Provider); err != nil || route != a.Callback {
		t.Fatal(route, err)
	}
	if _, err = s.GuestOAuthRoute(ctx, "state", "other/provider/search"); !errors.Is(err, connection.ErrOAuth) {
		t.Fatal(err)
	}
	if _, err = s.TakeGuestOAuth(ctx, strings.TrimPrefix(key, "end-user.")); !errors.Is(err, connection.ErrOAuth) {
		t.Fatal(err)
	}
	var won atomic.Int32
	var group sync.WaitGroup
	for range 16 {
		group.Go(func() {
			v, err := s.TakeGuestOAuth(ctx, key)
			if err == nil {
				if !reflect.DeepEqual(v, a) {
					t.Error("attempt mismatch")
				}
				won.Add(1)
			} else if !errors.Is(err, connection.ErrOAuth) {
				t.Error(err)
			}
		})
	}
	group.Wait()
	if won.Load() != 1 {
		t.Fatal("callback consumers", won.Load())
	}
	a.Guard = &connection.Guard{ID: uuid.NewString(), Revision: 12}
	a.Target, a.Workflow, a.Name = nil, "", ""
	key, err = s.SaveGuestOAuth(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	server.FastForward(5 * time.Minute)
	if _, err = s.TakeGuestOAuth(ctx, key); !errors.Is(err, connection.ErrOAuth) {
		t.Fatal(err)
	}
	if route, err := s.GuestOAuthRoute(ctx, "state", a.Provider); err != nil || route != "" {
		t.Fatal(route, err)
	}
}
