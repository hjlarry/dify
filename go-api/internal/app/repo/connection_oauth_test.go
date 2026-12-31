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
	t.Cleanup(func() { _ = db.Close() })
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

func TestGuestRefreshLease(t *testing.T) {
	server := miniredis.RunT(t)
	db := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = db.Close() })
	s := repo.Store{Cache: db, Prefix: "workspace"}
	ctx := t.Context()
	g := connection.Guest{Tenant: uuid.NewString(), App: uuid.NewString(), User: uuid.NewString()}
	guard := connection.Guard{ID: uuid.NewString(), Revision: 7}
	key := "workspace:end_user_connection_refresh:{" + g.Tenant + "::" + g.User + ":" + guard.ID + ":7}"
	result := connection.RefreshResult{
		View:     connection.CheckView{ID: guard.ID, State: "connected", Check: connection.Check{At: 100}},
		Revision: 8, Client: connection.ClientRef{Source: "workspace", Configuration: uuid.NewString(), Fingerprint: strings.Repeat("a", 64), Artifact: "org/demo:0.1.0@abcdef"}}
	result.View.Check.Status = "valid"
	for _, cause := range []error{nil, connection.ErrSecret, connection.ErrConflict} {
		var calls atomic.Int32
		entered, release := make(chan struct{}), make(chan struct{})
		run := func(owned func() error) (connection.RefreshResult, error) {
			if calls.Add(1) == 1 {
				close(entered)
			}
			<-release
			if err := owned(); err != nil {
				return connection.RefreshResult{}, err
			}
			if cause != nil {
				return connection.RefreshResult{}, cause
			}
			return result, nil
		}
		done := make(chan error, 2)
		request := func() {
			got, err := s.RefreshGuestGrant(ctx, g, guard, run)
			if err == nil && !reflect.DeepEqual(got, result) {
				err = errors.New("incomplete refresh")
			}
			done <- err
		}
		go request()
		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			t.Fatal("missing lease")
		}
		token, _ := server.Get(key)
		if len(token) != 32 || server.TTL(key) != time.Minute {
			t.Fatal("incorrect key or TTL")
		}
		commands := server.CommandCount()
		go request()
		deadline := time.Now().Add(2 * time.Second)
		for server.CommandCount() < commands+2 && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		close(release)
		for range 2 {
			if err := <-done; !errors.Is(err, cause) {
				t.Fatal(err, cause)
			}
		}
		if calls.Load() != 1 || server.Exists(key) || server.TTL(key+":result:"+token) != time.Minute {
			t.Fatal("shared operation", calls.Load())
		}
	}
	_, err := s.RefreshGuestGrant(ctx, g, guard, func(owned func() error) (connection.RefreshResult, error) {
		server.FastForward(time.Minute)
		if owned() == nil {
			t.Error("expired lease reported as valid")
		}
		if err := server.Set(key, "new-leader"); err != nil {
			t.Error(err)
		}
		return result, nil
	})
	active, _ := server.Get(key)
	if !errors.Is(err, connection.ErrCheckUnavailable) || active != "new-leader" {
		t.Fatal(active, err)
	}
}
