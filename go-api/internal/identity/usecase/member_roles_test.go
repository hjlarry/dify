package usecase

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

type memberWriteProbe struct {
	domain.AccountStore
	target domain.MemberTarget
	wrote  string
}

func (p *memberWriteProbe) MemberTarget(_ context.Context, tenant, actor, member string) (domain.MemberTarget, error) {
	if tenant != p.target.Tenant || actor != p.target.Actor || member != p.target.Member {
		return domain.MemberTarget{}, domain.ErrMemberMissing
	}
	return p.target, nil
}

func (p *memberWriteProbe) ChangeMemberRole(_ context.Context, target domain.MemberTarget, role string, rbac bool) error {
	if target != p.target || !rbac {
		return domain.ErrMembershipChanged
	}
	p.wrote = role
	return nil
}

type roleGatewayProbe struct {
	commercial.CommunityPorts
	plan    string
	allow   bool
	bound   map[string][]commercial.RBACRole
	changes []string
}

func (p *roleGatewayProbe) Subscription(context.Context, string, bool) (commercial.TenantEntitlements, error) {
	return commercial.TenantEntitlements{Plan: p.plan}, nil
}
func (p *roleGatewayProbe) CheckPermission(_ context.Context, _, _, permission, resource string) (bool, error) {
	return p.allow && permission == "workspace.role.manage" && resource == "", nil
}

func systemRole(tag string) commercial.RBACRole {
	return commercial.RBACRole{ID: tag + "-id", Builtin: true, Category: "global_system_default", Tag: tag}
}

func (p *roleGatewayProbe) WorkspaceRoles(context.Context, string, string, commercial.RoleQuery) (commercial.RoleList, error) {
	return commercial.RoleList{Data: []commercial.RBACRole{systemRole("owner"), systemRole("no_access"), systemRole("admin")}}, nil
}
func (p *roleGatewayProbe) BoundRoles(_ context.Context, _, _, member, _ string) (commercial.BoundRoles, error) {
	return commercial.BoundRoles{Account: member, Roles: p.bound[member]}, nil
}
func (p *roleGatewayProbe) ReplaceRoles(_ context.Context, _, _, member, _ string, ids []string) (commercial.BoundRoles, error) {
	p.changes = append(p.changes, member)
	p.changes = append(p.changes, ids...)
	return commercial.BoundRoles{Account: member}, nil
}

func TestMemberRoleBindings(t *testing.T) {
	ctx := t.Context()
	m := domain.MemberTarget{Tenant: "tenant", Actor: "actor", Member: uuid.NewString(), ActorRole: "owner", Role: "normal"}
	store := &memberWriteProbe{target: m}
	gw := &roleGatewayProbe{plan: "sandbox", bound: map[string][]commercial.RBACRole{}}
	c := Console{Accounts: store, Enterprise: gw, SaaS: gw}
	c.Config.Edition = "CLOUD"
	c.Config.RBACEnabled = true
	subject := domain.ConsoleSubject{AccountID: m.Actor, Workspace: domain.Workspace{ID: m.Tenant, Role: "owner"}}
	change := func(role string) error { return c.ChangeMemberRole(ctx, subject, m.Member, role) }
	var rejection *domain.Rejection
	if err := change("admin"); !errors.As(err, &rejection) || rejection.Code != "paid_plan_required" {
		t.Fatal(err)
	}
	gw.plan = "professional"
	if err := change("admin"); !errors.Is(err, domain.ErrMemberDenied) {
		t.Fatal(err)
	}
	gw.allow = true
	gw.bound[m.Member] = []commercial.RBACRole{systemRole("owner")}
	if err := change("admin"); !errors.Is(err, domain.ErrMemberDenied) {
		t.Fatal(err)
	}
	delete(gw.bound, m.Member)
	if err := change("owner"); !errors.Is(err, domain.ErrMemberDenied) {
		t.Fatal(err)
	}
	if len(gw.changes) > 0 || store.wrote != "" {
		t.Fatal("rejected request made changes")
	}
	for _, keep := range []string{"no_access-id", "custom"} {
		gw.bound[m.Actor] = []commercial.RBACRole{systemRole("owner")}
		if keep == "custom" {
			gw.bound[m.Actor] = append(gw.bound[m.Actor], commercial.RBACRole{ID: keep})
		}
		if err := change("owner"); err != nil || store.wrote != "owner" || !slices.Equal(gw.changes, []string{m.Actor, keep, m.Member, "owner-id"}) {
			t.Fatalf("role transfer: %v %v %q", err, gw.changes, store.wrote)
		}
		gw.changes = nil
		store.wrote = ""
	}
}
