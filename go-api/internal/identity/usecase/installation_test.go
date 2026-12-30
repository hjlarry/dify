package usecase_test

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/identity/consoletest"
	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestCommunityHeartbeat(t *testing.T) {
	c := consoletest.New(t, config.Config{})
	ctx := t.Context()
	now := time.Date(2026, 12, 31, 0, 5, 0, 0, time.UTC)
	var events []string
	var instance string
	var success bool
	c.Auth.ReportInstance = func(_ context.Context, s domain.Instance, install bool, at time.Time) bool {
		if uuid.Validate(s.ID) != nil || s.Version != "1.17.9" || instance != "" && s.ID != instance || at.Location() != time.UTC {
			t.Error("unstable instance or non-UTC event")
		}
		instance = s.ID
		if install {
			events = append(events, "install")
		} else {
			events = append(events, "heartbeat")
		}
		return success
	}
	at := func(when time.Time) {
		t.Helper()
		if err := c.Auth.CommunityHeartbeat(ctx, when); err != nil {
			t.Fatal(err)
		}
	}
	at(now)
	pgtest.Exec(t, c.Storage.PG, `INSERT INTO dify_setups(version,setup_at) VALUES('1.17.9','2026-03-18'),('1.18.0','2026-05-01')`)
	c.Auth.Config.Edition = "ENTERPRISE"
	at(now)
	if len(events) > 0 {
		t.Fatal("unexpected event")
	}
	c.Auth.Config.Edition = "COMMUNITY"
	var wg sync.WaitGroup
	ids := make(chan string, 16)
	for range 16 {
		wg.Go(func() {
			s, err := c.Auth.Accounts.CommunityInstance(ctx)
			if err != nil {
				t.Error(err)
			}
			ids <- s.ID
		})
	}
	wg.Wait()
	close(ids)
	at(now)
	for id := range ids {
		if instance != id {
			t.Fatal("concurrent setup diverged")
		}
	}
	s, err := c.Auth.Accounts.CommunityInstance(ctx)
	if err != nil || s.Installed || !s.Heartbeat.IsZero() {
		t.Fatal("failed delivery acknowledged", err)
	}
	success = true
	at(now)
	at(now.Add(-time.Hour))
	at(now.Add(23 * time.Hour).In(time.FixedZone("CST", 8*3600)))
	at(now.Add(24 * time.Hour))
	if !slices.Equal(events, []string{"install", "heartbeat", "install", "heartbeat", "heartbeat"}) {
		t.Fatal(events)
	}
	s, err = c.Auth.Accounts.CommunityInstance(ctx)
	if err != nil || !s.Installed || !s.Heartbeat.Equal(now.Add(24*time.Hour)) {
		t.Fatal(err, s)
	}
}
