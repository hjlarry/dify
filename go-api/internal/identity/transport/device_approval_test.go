package transport_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/identity/usecase"
)

type interruptedDevice struct {
	domain.Sessions
	failure string
}

var errLostDeviceReply = errors.New("device store unavailable")

func (s *interruptedDevice) ResolveDevice(ctx context.Context, code, owner string, p *domain.DevicePayload) error {
	switch s.failure {
	case "lost":
		return domain.ErrDeviceStateLost
	case "pending":
		return errLostDeviceReply
	case "confirmed", "consumed", "unreadable":
		if err := s.Sessions.ResolveDevice(ctx, code, owner, p); err != nil {
			return err
		}
		if s.failure == "consumed" {
			if _, err := s.ConsumeDevice(ctx, code); err != nil {
				return err
			}
		}
		return errLostDeviceReply
	}
	return s.Sessions.ResolveDevice(ctx, code, owner, p)
}
func (s *interruptedDevice) LoadDevice(ctx context.Context, code string) (*domain.DeviceState, error) {
	if s.failure == "unreadable" {
		return nil, errLostDeviceReply
	}
	return s.Sessions.LoadDevice(ctx, code)
}
func (s *interruptedDevice) InvalidateOAuth(ctx context.Context, digests ...string) error {
	if s.failure == "cache" {
		s.failure = ""
		return errLostDeviceReply
	}
	return s.Sessions.InvalidateOAuth(ctx, digests...)
}

func TestDeviceApprovalRecovery(t *testing.T) {
	f := openTest(t)
	c, ctx := f.auth, t.Context()
	c.Config.KnownDeviceClients = "difyctl,another"
	c.Config.OAuthDeviceTTL = 72 * time.Hour
	subject := domain.ConsoleSubject{AccountID: f.owner, Workspace: domain.Workspace{ID: f.tenant}}
	sessions := &interruptedDevice{Sessions: c.Sessions}
	c.Sessions = sessions
	if _, err := c.StartDevice(ctx, "other", "test", "ip", "https://api"); !errors.Is(err, domain.ErrDeviceClient) {
		t.Fatal(err)
	}
	start := func() usecase.DeviceAuthorization {
		t.Helper()
		v, err := c.StartDevice(ctx, "difyctl", "local", "ip", "https://api")
		if err != nil || v.Verification != "https://studio.example.org/device" || v.Expires != 900 || v.Interval != 5 {
			t.Fatal(err)
		}
		lookup, err := c.LookupDevice(ctx, strings.ToLower(v.UserCode))
		if err != nil || !lookup.Valid || lookup.Remaining != 900 || lookup.Client == nil || *lookup.Client != "difyctl" {
			t.Fatal(lookup, err)
		}
		return v
	}
	approve := func(failure string, want error) usecase.DeviceAuthorization {
		t.Helper()
		v := start()
		sessions.failure = failure
		if err := c.ApproveDevice(ctx, subject, v.UserCode); !errors.Is(err, want) {
			t.Fatalf("%s got %v want %v", failure, err, want)
		}
		sessions.failure = ""
		return v
	}
	poll := func(v usecase.DeviceAuthorization, want error) *domain.DevicePayload {
		t.Helper()
		out, err := c.PollDevice(ctx, v.Code, "another")
		if !errors.Is(err, want) {
			t.Fatalf("got %v want %v", err, want)
		}
		return out
	}
	original := approve("", nil)
	p := poll(original, nil)
	exp, err := time.Parse(time.RFC3339Nano, p.Expires)
	if err != nil || time.Until(exp) > 72*time.Hour || time.Until(exp) < 71*time.Hour || p.Default == nil || *p.Default != f.tenant || len(p.Workspaces) != 1 || p.Account.ID != f.owner || p.Subject != "account" || !strings.HasPrefix(p.Token, "dfoa_") || len(p.Token) != 48 {
		t.Fatal("unexpected poll credentials", err)
	}
	digest := domain.OAuthDigest(p.Token)
	key := "isolated:auth:token:" + digest
	for _, bad := range []string{"cache", "lost", "pending"} {
		want := errLostDeviceReply
		if bad == "lost" {
			want = domain.ErrDeviceStateLost
		}
		if err := f.redis.Set(key, "cached"); err != nil {
			t.Error(err)
		}
		denied := approve(bad, want)
		if ok, err := c.Accounts.DeviceTokenLive(ctx, p.TokenID, digest); err != nil || !ok || f.redis.Exists(key) {
			t.Fatal("failed to roll back", bad, ok, err)
		}
		poll(denied, domain.ErrDevicePending)
	}
	confirmed := approve("confirmed", nil)
	if ok, err := c.Accounts.DeviceTokenLive(ctx, p.TokenID, digest); err != nil || ok {
		t.Fatal("stale credential", err)
	}
	if err := c.DenyDevice(ctx, confirmed.UserCode); !errors.Is(err, domain.ErrDeviceResolved) {
		t.Fatal(err)
	}
	lookup, err := c.LookupDevice(ctx, confirmed.UserCode)
	if err != nil || lookup.Valid || lookup.Client == nil || lookup.Remaining != 0 {
		t.Fatal(err, lookup)
	}
	superseding := approve("unreadable", domain.ErrDeviceUncertain)
	poll(confirmed, domain.ErrDeviceReplaced)
	poll(superseding, nil)
	poll(superseding, domain.ErrDeviceSlow)
	consumed := approve("consumed", domain.ErrDeviceUncertain)
	poll(consumed, domain.ErrDeviceExpired)
	var count int
	if err := f.db.QueryRow(ctx, `SELECT count(*) FROM oauth_access_tokens WHERE account_id=$1 AND revoked_at IS NULL`, f.owner).Scan(&count); err != nil || count != 1 {
		t.Fatal("possible delivery must remain valid", count, err)
	}
}

type unavailableDeviceDB struct{ domain.AccountStore }

func (unavailableDeviceDB) DeviceTokenLive(context.Context, string, string) (bool, error) {
	return false, errLostDeviceReply
}

func TestDeviceApprovalDeniedAndRetry(t *testing.T) {
	f := openTest(t)
	c, ctx := f.auth, t.Context()
	c.Config.KnownDeviceClients = "cli"
	c.Config.ConsoleWebURL = ""
	v, err := c.StartDevice(ctx, "cli", "local", "", "https://api/")
	if err != nil || v.Verification != "https://api/device" {
		t.Fatal(err)
	}
	if err := c.DenyDevice(ctx, v.UserCode); err != nil {
		t.Fatal(err)
	}
	if _, err := c.PollDevice(ctx, v.Code, ""); !errors.Is(err, domain.ErrDeviceDenied) {
		t.Fatal(err)
	}
	if err := c.DenyDevice(ctx, v.UserCode); !errors.Is(err, domain.ErrDeviceUnknown) {
		t.Fatal(err)
	}
	subject := domain.ConsoleSubject{AccountID: f.owner, Workspace: domain.Workspace{ID: f.tenant}}
	v, err = c.StartDevice(ctx, "cli", "local", "", "https://api")
	if err != nil {
		t.Fatal(err)
	}
	if err = c.ApproveDevice(ctx, subject, v.UserCode); err != nil {
		t.Fatal(err)
	}
	original := c.Accounts
	c.Accounts = unavailableDeviceDB{original}
	if _, err = c.PollDevice(ctx, v.Code, ""); !errors.Is(err, errLostDeviceReply) {
		t.Fatal(err)
	}
	c.Accounts = original
	f.redis.Del("isolated:device_code:" + v.Code + ":last_poll")
	if p, err := c.PollDevice(ctx, v.Code, ""); err != nil || p == nil {
		t.Fatal(err)
	}
}
