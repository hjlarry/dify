package transport_test

import (
	"context"
	"errors"
	"net/url"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

type enterpriseInvitations struct {
	commercial.CommunityPorts
	allowed     bool
	assignments map[string]string
}

func (p *enterpriseInvitations) WorkspacePolicy(_ context.Context, tenant string) (commercial.WorkspacePolicy, error) {
	return commercial.WorkspacePolicy{Tenant: tenant, AllowInvite: p.allowed}, nil
}
func (p *enterpriseInvitations) Permissions(context.Context, string, string, commercial.Resources) (commercial.Permissions, error) {
	return commercial.Permissions{Workspace: commercial.PermissionSet{Keys: []string{"workspace.member.manage"}}}, nil
}
func (p *enterpriseInvitations) WorkspaceRoles(context.Context, string, string, commercial.RoleQuery) (commercial.RoleList, error) {
	return commercial.RoleList{Data: []commercial.RBACRole{{ID: "custom"}, {ID: "admin-id", Tag: "admin", Builtin: true, Category: "global_system_default"}, {ID: "owner-id", Tag: "owner", Builtin: true, Category: "global_system_default"}}}, nil
}
func (p *enterpriseInvitations) ReplaceRoles(_ context.Context, _, _, target, _ string, ids []string) (commercial.BoundRoles, error) {
	p.assignments[target] = ids[0]
	return commercial.BoundRoles{Account: target}, nil
}

func TestEnterpriseInvitations(t *testing.T) {
	ctx := t.Context()
	f := fixture(t)
	jar := f.setup()
	identity := payload(f.expect("GET", "/identity", "", jar, 200))
	sc := domain.ConsoleSubject{AccountID: identity["account"].(string), Workspace: domain.Workspace{ID: identity["tenant"].(string), Role: "owner"}}
	p := &enterpriseInvitations{assignments: map[string]string{}}
	f.auth.Enterprise = p
	f.auth.Config.EnterpriseEnabled = true
	f.auth.Config.RBACEnabled = true
	f.auth.Config.InviteTTL = time.Hour
	addresses := []string{"pending@example.org"}
	if _, err := f.auth.InviteMembers(ctx, sc, addresses, "custom", "", false); err == nil {
		t.Fatal("workspace policy ignored")
	}
	p.allowed = true
	for _, invalid := range []string{"owner-id", "unknown"} {
		if _, err := f.auth.InviteMembers(ctx, sc, addresses, invalid, "", false); !errors.Is(err, domain.ErrMemberInvalidRole) {
			t.Fatal(invalid, err)
		}
	}
	results, err := f.auth.InviteMembers(ctx, sc, addresses, "custom", "", false)
	if err != nil || len(results) != 1 || results[0].URL == nil || p.assignments[results[0].Account] != "custom" {
		t.Fatal(results, err)
	}
	if _, queued, err := f.auth.Sessions.ClaimAccessSync(ctx); err != nil || queued {
		t.Fatal("pending access", err)
	}
	link, err := url.Parse(*results[0].URL)
	if err != nil {
		t.Fatal(err)
	}
	cmd := domain.Activation{InviteLookup: domain.InviteLookup{Token: link.Query().Get("token")}, Name: "Pending", Zone: "Asia/Shanghai", Language: "zh-Hans"}
	if err = f.auth.Activate(ctx, cmd, ""); err != nil {
		t.Fatal("activation", err)
	}
	claim := func(id string) domain.AccessSync {
		t.Helper()
		j, ok, err := f.auth.Sessions.ClaimAccessSync(ctx)
		if err != nil || !ok || j.Member != id || j.Actor != sc.AccountID || j.Tenant != sc.ID || j.Join == "" {
			t.Fatal(j, err)
		}
		if err = f.auth.Sessions.SettleAccessSync(ctx, j, 0); err != nil {
			t.Fatal(err)
		}
		return j
	}
	claim(results[0].Account)
	active := uuid.NewString()
	pgtest.Exec(t, f.db, "INSERT INTO accounts(id,email,name,status) VALUES($1,'active@example.org','Active','active')", active)
	results, err = f.auth.InviteMembers(ctx, sc, []string{"active@example.org"}, "admin", "", true)
	if err != nil || len(results) != 1 || results[0].URL != nil || results[0].Account != active || p.assignments[active] != "admin-id" {
		t.Fatal(results, err)
	}
	job := claim(active)
	if got, err := f.auth.Accounts.MemberTarget(ctx, sc.ID, sc.AccountID, active); err != nil || got.Role != "normal" || got.Join != job.Join {
		t.Fatal(got, err)
	}
}
