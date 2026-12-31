package usecase

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

type failingAppend struct {
	commercial.EnterprisePort
	domain.Sessions
	domain.AccountStore
	job   domain.AccessSync
	delay time.Duration
}

func (s *failingAppend) ClaimAccessSync(context.Context) (domain.AccessSync, bool, error) {
	return s.job, true, nil
}
func (s *failingAppend) SettleAccessSync(_ context.Context, j domain.AccessSync, d time.Duration) error {
	s.job = j
	s.delay = d
	return nil
}
func (*failingAppend) AccessSyncPage(_ context.Context, _ domain.AccessSync, n int32) ([]string, error) {
	return make([]string, n), nil
}
func (*failingAppend) WhitelistConfigs(context.Context, string, string, string, []string) (commercial.WhitelistConfigs, error) {
	return commercial.WhitelistConfigs{Data: []commercial.WhitelistConfig{{Resource: "app", ResourceWhitelist: commercial.ResourceWhitelist{Automatic: true}}}}, nil
}
func (*failingAppend) AppendWhitelist(context.Context, string, string, string, []commercial.WhitelistEntry) error {
	return domain.ErrUnavailable
}

func TestAccessRetryBudget(t *testing.T) {
	s := &failingAppend{job: domain.AccessSync{Kind: "app", Resource: "app", After: "previous"}}
	c := Console{Sessions: s, Accounts: s, Enterprise: s}
	for n := 0; n < 4; n++ {
		ok, err := c.processAccessSync(t.Context())
		if !ok || !errors.Is(err, domain.ErrUnavailable) || s.job.After != "previous" || s.job.Kind != "app" {
			t.Fatal(n, s.job, err)
		}
		if n < 3 {
			if s.job.Attempts != n+1 || s.delay != time.Minute || accessSyncError(err) != "retry" {
				t.Fatal(s.job, s.delay)
			}
		} else if s.delay != 0 || !errors.Is(err, errSyncExhausted) || accessSyncError(err) != "attempts_exhausted" {
			t.Fatal(err, s.delay)
		}
	}
}
