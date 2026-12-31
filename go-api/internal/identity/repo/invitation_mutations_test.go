package repo_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/identity/repo"
)

func TestWorkspaceInvitationAdmission(t *testing.T) {
	ctx := t.Context()
	r := miniredis.RunT(t)
	db := redis.NewClient(&redis.Options{Addr: r.Addr()})
	t.Cleanup(func() { _ = db.Close() })
	s, peer := repo.NewSessions(db, "env"), repo.NewSessions(db, "env")
	tenant, account := uuid.NewString(), uuid.NewString()
	index := "env:member_invite:pending:" + tenant
	state := "env:member_invite:subject:" + tenant + ":" + account + ":state"
	lock := "env:workspace_member_invite:" + tenant
	issue := func(token, id, email string) {
		data, _ := json.Marshal(domain.Invitation{AccountID: id, WorkspaceID: tenant, Email: email, Role: "admin"})
		if err := db.Set(ctx, "env:member_invite:token:"+token, data, time.Hour).Err(); err != nil {
			t.Fatal(err)
		}
		if token != "unindexed" {
			if err := db.ZAdd(ctx, index, redis.Z{Score: float64(time.Now().Unix() + 3600), Member: token}).Err(); err != nil {
				t.Fatal(err)
			}
		}
	}
	issue("old", account, "old@example.org")
	issue("same", uuid.NewString(), "A@EXAMPLE.ORG")
	issue("unindexed", account, "a@example.org")
	next := domain.Invitation{WorkspaceID: tenant, AccountID: account, Email: "a@example.org", Role: "editor", Token: "active"}
	mail := &domain.AccountMail{ID: uuid.NewString(), To: next.Email, Subject: "Welcome", HTML: "<p>Welcome</p>", Invitation: next.Token}
	issue("other", uuid.NewString(), "other@example.org")
	if err := s.WithInvitations(ctx, tenant, func(ctx context.Context) error {
		if !r.Exists(lock) {
			t.Fatal("missing legacy lock")
		}
		wait, cancel := context.WithTimeout(ctx, 25*time.Millisecond)
		defer cancel()
		if err := peer.WithInvitations(wait, tenant, func(context.Context) error { t.Fatal("concurrent admission"); return nil }); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
		return s.ReplaceInvitations(ctx, next, mail, time.Hour)
	}); err != nil || r.Exists(lock) {
		t.Fatal(err)
	}
	for _, token := range []string{"old", "same", "unindexed"} {
		if _, err := s.Invitation(ctx, domain.InviteLookup{Token: token}); !errors.Is(err, domain.ErrInvite) {
			t.Fatal(token, err)
		}
	}
	if _, err := peer.Invitation(ctx, domain.InviteLookup{Token: "active"}); err != nil {
		t.Fatal(err)
	}
	if queued, ok, err := peer.ClaimAccountMail(ctx); err != nil || !ok || queued.ID != mail.ID || queued.Invitation != "active" {
		t.Fatal("delivery", err)
	}
	if list, err := s.PendingInvitations(ctx, tenant); err != nil || len(list) != 2 {
		t.Fatal(list, err)
	}
	next.Token = "replacement"
	mail.Invitation = next.Token
	mail.ID = ""
	if err := s.ReplaceInvitations(ctx, next, mail, time.Hour); !errors.Is(err, domain.ErrUnavailable) {
		t.Fatal(err)
	}
	if _, err := s.Invitation(ctx, domain.InviteLookup{Token: "active"}); err != nil || r.Exists("env:member_invite:token:replacement") {
		t.Fatal("failed delivery published a token or retired the old link", err)
	}
	r.FastForward(10 * time.Minute)
	if err := peer.WithInvitations(ctx, tenant, func(ctx context.Context) error {
		return peer.ReplaceInvitations(ctx, domain.Invitation{WorkspaceID: tenant, AccountID: account, Email: next.Email}, nil, 72*time.Hour)
	}); err != nil {
		t.Fatal(err)
	}
	if yes, err := s.InvitationsRevoked(ctx, tenant, account); !yes || err != nil || r.TTL(state) != 50*time.Minute {
		t.Fatal(yes, err, r.TTL(state))
	}
	if _, err := s.Invitation(ctx, domain.InviteLookup{Token: "active"}); !errors.Is(err, domain.ErrInvite) {
		t.Fatal(err)
	}
	if _, err := s.Invitation(ctx, domain.InviteLookup{Token: "other"}); err != nil || db.ZCard(ctx, index).Val() != 1 {
		t.Fatal(err)
	}
	if err := s.WithInvitations(ctx, tenant, func(ctx context.Context) error { return r.Set(lock, "replacement") }); !errors.Is(err, domain.ErrMembershipChanged) || !r.Exists(lock) {
		t.Fatal("lost lease", err)
	}
	if err := s.QueueMemberRemoval(ctx, tenant, account); err != nil {
		t.Fatal(err)
	}
	var event map[string]any
	if raw, err := db.RPop(ctx, "env:enterprise:member:sync:queue").Bytes(); err != nil || json.Unmarshal(raw, &event) != nil || event["type"] != "sync_member_deletion_from_workspace" || event["member_id"] != account || event["workspace_id"] != tenant || event["source"] != "workspace_member_removed" || event["retry_count"] != float64(0) {
		t.Fatal(event, err)
	}
}
