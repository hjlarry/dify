package repo_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/identity/repo"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestPrepareInvitation(t *testing.T) {
	ctx, pg := t.Context(), pgtest.Open(t)
	s := repo.New(pg, "")
	sc := domain.ConsoleSubject{AccountID: uuid.NewString(), Workspace: domain.Workspace{ID: uuid.NewString(), Role: "owner"}}
	exec := func(q string, args ...any) { t.Helper(); pgtest.Exec(t, pg, q, args...) }
	exec("INSERT INTO tenants(id,name) VALUES($1,'Tenant')", sc.ID)
	exec("INSERT INTO accounts(id,name,email,status) VALUES($1,'Owner','owner@example.org','active')", sc.AccountID)
	exec("INSERT INTO tenant_account_joins(tenant_id,account_id,role) VALUES($1,$2,'owner')", sc.ID, sc.AccountID)
	find := func(email string) domain.InviteAccount {
		t.Helper()
		a, err := s.InviteAccount(ctx, sc.ID, email)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	count := func(n int64) {
		t.Helper()
		if got, err := s.CountMembers(ctx, sc.ID); got != n || err != nil {
			t.Fatal(got, err)
		}
	}
	req := domain.PrepareInvitation{Email: "Guest.Name+org@googlemail.com", Language: "zh-Hans"}
	result, err := s.PrepareInvitation(ctx, sc, req)
	if err != nil || result.Inviter != "Owner" || result.Workspace != "Tenant" {
		t.Fatal(result, err)
	}
	a := find("guestname@gmail.com")
	if a != result.Recipient || a.Status != "pending" || a.Role != "" || a.Email != "guest.name+org@googlemail.com" || a.Language != "zh-Hans" {
		t.Fatal(a)
	}
	count(1)
	if _, err = s.PrepareInvitation(ctx, sc, req); !errors.Is(err, domain.ErrMembershipChanged) {
		t.Fatal("stale account", err)
	}
	req.Account = a
	if next, err := s.PrepareInvitation(ctx, sc, req); err != nil || next != result {
		t.Fatal(next, err)
	}
	req.RBAC = true
	if _, err = s.PrepareInvitation(ctx, sc, req); err != nil {
		t.Fatal(err)
	}
	count(2)
	exec("UPDATE accounts SET status='active' WHERE id=$1", a.ID)
	req.Account = find(a.Email)
	if _, err = s.PrepareInvitation(ctx, sc, req); !errors.Is(err, domain.ErrAlreadyMember) {
		t.Fatal(err)
	}
	req = domain.PrepareInvitation{Email: "new@example.org", RBAC: true}
	exec("INSERT INTO knowledge_fs_control_spaces(tenant_id,owner_account_id,provisioning_key) VALUES($1,$2,'space')", sc.ID, sc.AccountID)
	if _, err = s.PrepareInvitation(ctx, sc, req); !errors.Is(err, domain.ErrUnavailable) || find(req.Email).ID != "" {
		t.Fatal("partial account creation", err)
	}
	exec("INSERT INTO knowledge_fs_authorization_revisions(tenant_id,control_space_id) SELECT tenant_id,id FROM knowledge_fs_control_spaces WHERE tenant_id=$1", sc.ID)
	result, err = s.PrepareInvitation(ctx, sc, req)
	if err != nil {
		t.Fatal(err)
	}
	count(3)
	var current bool
	var epoch int
	if err = pg.QueryRow(ctx, `SELECT j.current,r.membership_epoch FROM tenant_account_joins j JOIN knowledge_fs_authorization_revisions r ON r.tenant_id=j.tenant_id WHERE j.account_id=$1 AND j.tenant_id=$2`, result.Recipient.ID, sc.ID).Scan(&current, &epoch); err != nil || !current || epoch != 1 {
		t.Fatal(current, epoch, err)
	}
	exec("UPDATE tenant_account_joins SET role='editor' WHERE account_id=$1", sc.AccountID)
	if _, err = s.PrepareInvitation(ctx, sc, domain.PrepareInvitation{Email: "denied@example.org"}); !errors.Is(err, domain.ErrMemberDenied) {
		t.Fatal(err)
	}
}
