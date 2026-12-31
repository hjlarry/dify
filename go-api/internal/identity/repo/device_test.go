package repo

import (
	"errors"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

func TestDeviceFlow(t *testing.T) {
	r := miniredis.RunT(t)
	db := redis.NewClient(&redis.Options{Addr: r.Addr()})
	t.Cleanup(func() { _ = db.Close() })
	s := NewSessions(db, "shared")
	ctx := t.Context()
	state, err := s.StartDevice(ctx, "dify-cli", "笔记本", "::1")
	if err != nil || !regexp.MustCompile("^[A-HJ-NP-Y3-9]{4}-[A-HJ-NP-Y3-9]{4}$").MatchString(state.UserCode) || len(state.Code) != 35 {
		t.Fatal(err)
	}
	found, err := s.LookupDevice(ctx, " "+strings.ToLower(state.UserCode)+" ")
	if err != nil || found == nil || *found != state || r.TTL("shared:device_code:"+state.Code) != domain.DeviceTTL {
		t.Fatal("lookup", err)
	}
	if got, err := s.ConsumeDevice(ctx, state.Code); err != nil || got != nil {
		t.Fatal("pending consumed", err)
	}
	var wg sync.WaitGroup
	var won atomic.Int32
	race := func(test func() bool) {
		won.Store(0)
		for range 16 {
			wg.Go(func() {
				if test() {
					won.Add(1)
				}
			})
		}
		wg.Wait()
		if won.Load() != 1 {
			t.Fatal("expected one winner", won.Load())
		}
	}
	race(func() bool {
		ok, err := s.RecordDevicePoll(ctx, state.Code)
		if err != nil {
			t.Error(err)
		}
		return ok
	})
	db.Set(ctx, s.deviceKey(state.Code)+":last_poll", "1.05", time.Minute)
	if ok, err := s.RecordDevicePoll(ctx, state.Code); err != nil || !ok {
		t.Fatal("delayed poll", err)
	}
	r.FastForward(domain.DeviceTTL - 2*time.Second)
	payload := &domain.DevicePayload{TokenID: "id", Token: "example", Workspaces: []domain.DeviceWorkspace{}, Subject: "external_sso"}
	for range 2 {
		if err := s.ResolveDevice(ctx, state.Code, "owner", payload); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.ResolveDevice(ctx, state.Code, "other", nil); !errors.Is(err, domain.ErrDeviceStateLost) {
		t.Fatal(err)
	}
	if err := s.ResolveDevice(ctx, state.Code, "other", payload); !errors.Is(err, domain.ErrDeviceStateLost) {
		t.Fatal(err)
	}
	if ttl := r.TTL(s.deviceKey(state.Code)); ttl != time.Minute {
		t.Fatal(ttl)
	}
	r.FastForward(3 * time.Second)
	if err := r.Set(s.userCodeKey(state.UserCode), "reallocated"); err != nil {
		t.Fatal(err)
	}
	race(func() bool {
		v, err := s.ConsumeDevice(ctx, state.Code)
		if err != nil {
			t.Error(err)
		}
		if v == nil {
			return false
		}
		if v.Status != domain.DeviceApproved || v.Marker == nil || *v.Marker != "transition:owner:id" || v.Payload == nil || v.Payload.Workspaces == nil || v.Payload.Token != "example" {
			t.Error("approved state changed")
		}
		return true
	})
	if val, err := r.Get(s.userCodeKey(state.UserCode)); err != nil || val != "reallocated" {
		t.Fatal("clobbered reallocated user code")
	}
	if err := s.ResolveDevice(ctx, state.Code, "owner", payload); !errors.Is(err, domain.ErrDeviceStateLost) {
		t.Fatal(err)
	}
}
func TestDeviceDenialAndGuards(t *testing.T) {
	r := miniredis.RunT(t)
	db := redis.NewClient(&redis.Options{Addr: r.Addr()})
	t.Cleanup(func() { _ = db.Close() })
	s := NewSessions(db, "")
	ctx := t.Context()
	claim := func(owner string, want bool) {
		t.Helper()
		if ok, err := s.ClaimDeviceApproval(ctx, "guard", owner, time.Minute); err != nil || ok != want {
			t.Fatal("claim", ok, err)
		}
	}
	claim("a", true)
	claim("b", false)
	r.FastForward(time.Minute)
	claim("b", true)
	if err := s.ReleaseDeviceApproval(ctx, "guard", "a"); err != nil {
		t.Fatal(err)
	}
	claim("c", false)
	if err := s.ReleaseDeviceApproval(ctx, "guard", "b"); err != nil {
		t.Fatal(err)
	}
	claim("c", true)
	state, err := s.StartDevice(ctx, "cli", "x", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ResolveDevice(ctx, state.Code, "deny", nil); err != nil {
		t.Fatal(err)
	}
	if err := s.ResolveDevice(ctx, state.Code, "approve", &domain.DevicePayload{}); !errors.Is(err, domain.ErrDeviceStateLost) {
		t.Fatal(err)
	}
	denied, err := s.ConsumeDevice(ctx, state.Code)
	if err != nil || denied == nil || denied.Status != domain.DeviceDenied || denied.Payload != nil || r.Exists(s.userCodeKey(state.UserCode)) {
		t.Fatal("denial not consumed")
	}
	expired, err := s.StartDevice(ctx, "cli", "x", "")
	if err != nil {
		t.Fatal(err)
	}
	r.FastForward(domain.DeviceTTL)
	if v, err := s.LookupDevice(ctx, expired.UserCode); err != nil || v != nil {
		t.Fatal("expired code accepted")
	}
}

func TestDeviceSSONonces(t *testing.T) {
	r := miniredis.RunT(t)
	db := redis.NewClient(&redis.Options{Addr: r.Addr()})
	defer func() { _ = db.Close() }()
	s := NewSessions(db, "shared")
	ctx := t.Context()
	var successes atomic.Int32
	var group sync.WaitGroup
	for range 16 {
		group.Go(func() {
			ok, err := s.ConsumeDeviceAssertion(ctx, "assertion")
			if err != nil {
				t.Error(err)
			} else if ok {
				successes.Add(1)
			}
		})
	}
	group.Wait()
	if successes.Load() != 1 {
		t.Fatal(successes.Load())
	}
	reserve := func(owner string, want bool) {
		t.Helper()
		if ok, err := s.ReserveDeviceApproval(ctx, "approval", owner); err != nil || ok != want {
			t.Fatal(owner, ok, err)
		}
	}
	reserve("", false)
	reserve("original", true)
	if err := s.ReleaseDeviceNonce(ctx, "approval", "other"); err != nil {
		t.Fatal(err)
	}
	reserve("other", false)
	r.FastForward(9 * time.Minute)
	reserve("original", true)
	r.FastForward(time.Minute)
	reserve("other", true)
	if err := s.ReleaseDeviceNonce(ctx, "approval", "other"); err != nil {
		t.Fatal(err)
	}
	reserve("third", true)
	if ok, err := s.ConsumeDeviceAssertion(ctx, "assertion"); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if ok, err := s.ConsumeDeviceAssertion(ctx, ""); err != nil || ok {
		t.Fatal(ok, err)
	}
	if ok, err := NewSessions(db, "isolated").ConsumeDeviceAssertion(ctx, "assertion"); !ok || err != nil {
		t.Fatal(ok, err)
	}
}
