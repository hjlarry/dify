package repo

import (
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

func TestMCPCodeRedemption(t *testing.T) {
	r := miniredis.RunT(t)
	db := redis.NewClient(&redis.Options{Addr: r.Addr()})
	t.Cleanup(func() { _ = db.Close() })
	s := NewSessions(db, "shared")
	ctx := t.Context()
	const code = "proof"
	if err := s.SaveMCPCode(ctx, code, domain.MCPAuthorizationCode{ClientID: "agent"}); err != nil {
		t.Fatal(err)
	}
	if v, err := s.LoadMCPCode(ctx, code); err != nil || v.ClientID != "agent" {
		t.Fatal(v, err)
	}
	const attempts = 16
	ch := make(chan string, attempts)
	for range attempts {
		go func() {
			grant := uuid.NewString()
			won, err := s.ReserveMCPCode(ctx, code, grant)
			if err != nil {
				t.Error(err)
			}
			if !won {
				grant = ""
			}
			ch <- grant
		}()
	}
	winner := ""
	for range attempts {
		if grant := <-ch; grant != "" {
			if winner != "" {
				t.Error("multiple grants")
			}
			winner = grant
		}
	}
	if winner == "" {
		t.Fatal("no grant")
	}
	if v, err := s.LoadMCPCode(ctx, code); err != nil || v != nil {
		t.Fatal("code not consumed", err)
	}
	if err := s.ReleaseMCPCode(ctx, code, "wrong"); err != nil {
		t.Fatal(err)
	}
	if replay, err := s.MCPCodeReplayed(ctx, code); err != nil || replay {
		t.Fatal(replay, err)
	}
	if grant, err := s.ReplayMCPCode(ctx, code); err != nil || grant != winner {
		t.Fatal(grant, err)
	}
	if replay, err := s.MCPCodeReplayed(ctx, code); err != nil || !replay {
		t.Fatal(replay, err)
	}
	if err := s.ReleaseMCPCode(ctx, code, winner); err != nil {
		t.Fatal(err)
	}
	if grant, err := s.ReplayMCPCode(ctx, code); err != nil || grant != "" {
		t.Fatal(grant, err)
	}
	if ok, err := s.ReserveMCPCode(ctx, code, "again"); err != nil || ok {
		t.Fatal("reuse after failed redemption", err)
	}
	r.FastForward(10 * time.Minute)
	if len(r.Keys()) != 0 {
		t.Fatal("leaked replay markers")
	}
	if err := s.SaveMCPCode(ctx, "expires", domain.MCPAuthorizationCode{}); err != nil {
		t.Fatal(err)
	}
	r.FastForward(time.Minute)
	if ok, err := s.ReserveMCPCode(ctx, "expires", "late"); err != nil || ok {
		t.Fatal("expired code", err)
	}
}
