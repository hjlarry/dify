package usecase

import (
	"context"
	"errors"
	"testing"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

type openAppStore struct {
	domain.AccountStore
	domain.OpenAppTarget
	w domain.Workspace
}

func (s *openAppStore) OpenApp(ctx context.Context, app string) (domain.OpenAppTarget, error) {
	if app != s.AppID {
		return domain.OpenAppTarget{}, domain.ErrOpenApp
	}
	return s.OpenAppTarget, nil
}
func (s *openAppStore) OpenWorkspace(ctx context.Context, user, tenant string) (domain.Workspace, error) {
	if user != "member" || tenant != s.w.ID {
		return domain.Workspace{}, domain.ErrOpenWorkspace
	}
	return s.w, nil
}
func (s *openAppStore) AuthorizeKey(ctx context.Context, key domain.OpenKey, tenant, app string) (domain.OpenResourceGrant, error) {
	if key.Tenant != s.w.ID || app != s.AppID || !s.Enabled {
		return domain.OpenResourceGrant{}, domain.ErrOpenResource
	}
	return domain.OpenResourceGrant{Workspace: s.w, Apps: []string{app}}, nil
}

type openEnterprise struct {
	commercial.CommunityPorts
	test, view, web       bool
	webErr, rbacErr       error
	mode, scene, resource string
}

func (e *openEnterprise) CheckAccess(ctx context.Context, w, user, scene, kind, id string) (bool, error) {
	e.scene, e.resource = scene, kind+"/"+id
	if scene == "app_view_layout" || scene == "agent_preview" {
		return e.view, e.rbacErr
	}
	return e.test, e.rbacErr
}
func (e *openEnterprise) CheckAppAccess(ctx context.Context, w, app, user, kind string) (bool, error) {
	if w != "w" || app != "app" || user != "member" || kind != "account" {
		return false, domain.ErrUnavailable
	}
	return e.web, e.webErr
}
func (e *openEnterprise) WebAppAccessMode(ctx context.Context, app string) (string, error) {
	return e.mode, e.webErr
}

func openSubjectFixture() (*Console, *openAppStore, *openEnterprise) {
	s := &openAppStore{w: domain.Workspace{ID: "w", Role: "normal", Status: "normal"}}
	s.AppID, s.TenantID, s.TenantStatus, s.Enabled = "app", "w", "normal", true
	e := &openEnterprise{}
	c := &Console{Accounts: s, Enterprise: e}
	return c, s, e
}

func TestOpenAppScopes(t *testing.T) {
	c, s, _ := openSubjectFixture()
	policy := domain.OpenPolicy{App: domain.DescribeApp, Grant: true, Personal: true, Resource: true}
	check := func(caller domain.OpenCaller, want string) {
		t.Helper()
		err := c.AuthorizeOpen(t.Context(), &caller, policy, "unrelated", "app", false)
		if want == "" {
			if err != nil || caller.App == nil || caller.App.AppID != "app" || caller.Account != "" && (caller.Workspace == nil || caller.Workspace.ID != "w") {
				t.Fatalf("%+v %v", caller, err)
			}
		} else if err == nil || err.Error() != want {
			t.Fatalf("want %q, got %v", want, err)
		}
	}
	user := domain.OpenCaller{Account: "member", Personal: &domain.PersonalGrant{PersonalScopes: domain.PersonalScopes{
		WorkspaceMode: "none", ResourceMode: "selected", Resources: []domain.PersonalRef{{Kind: "app", ID: "app"}},
	}}}
	check(user, "")
	policy.App = domain.ManageApp
	check(user, "Workspace is outside the PAT scope.")
	user.Personal.WorkspaceMode = "all"
	user.Personal.ResourceMode = "none"
	s.Enabled = false
	check(user, "")
	policy.App = domain.DescribeApp
	check(user, domain.ErrOpenAPIDisabled.Error())
	s.Enabled = true
	check(user, "App is outside the PAT scope.")
	user.Personal.ResourceMode = "all"
	s.w.Role = ""
	check(user, domain.ErrOpenWorkspace.Error())
	s.w.Role = "normal"
	s.TenantStatus = "archive"
	check(user, "workspace unavailable")
	s.TenantStatus = "normal"
	user.Personal = nil
	user.OAuth = &domain.OAuthBearer{Grant: "grant", Tenant: "other", Status: "active", Scope: "openapi:read"}
	check(user, "workspace_not_granted")
	user.OAuth.Tenant = "w"
	check(user, "")
	key := domain.OpenCaller{Key: &domain.OpenKey{Tenant: "w"}}
	check(key, "")
	s.TenantID = "reassigned"
	check(key, domain.ErrOpenResource.Error())
}

func TestOpenAppAccessDecisions(t *testing.T) {
	c, s, e := openSubjectFixture()
	c.Config.Edition = "ENTERPRISE"
	c.Config.RBACEnabled = true
	check := func(action domain.OpenAppAction, want error) {
		t.Helper()
		user := domain.OpenCaller{Account: "member"}
		if err := c.authorizeOpenApp(t.Context(), &user, action, "app"); !errors.Is(err, want) {
			t.Fatalf("want %v, got %v", want, err)
		}
	}
	check(domain.DescribeApp, domain.ErrPrivateApp)
	e.view = true
	check(domain.DescribeApp, nil)
	if e.scene != "app_view_layout" || e.resource != "app/app" {
		t.Fatal(e)
	}
	check(domain.RunApp, domain.ErrPrivateApp)
	s.AgentID = "ag"
	check(domain.DescribeApp, nil)
	if e.scene != "agent_preview" || e.resource != "agent/ag" {
		t.Fatal(e)
	}
	e.view = false
	e.webErr = domain.ErrUnavailable
	check(domain.DescribeApp, domain.ErrAppAccessUnknown)
	e.test = true
	check(domain.DescribeApp, nil)
	if e.scene != "agent_test_and_run" || e.resource != "agent/ag" {
		t.Fatal(e)
	}
	e.rbacErr = domain.ErrUnavailable
	check(domain.RunApp, domain.ErrAppAccessUnknown)
	s.Maintainer = "member"
	check(domain.RunApp, nil)
	s.Maintainer = ""
	e.webErr, e.web = nil, true
	check(domain.DescribeApp, nil)
	e.web = false
	check(domain.RunApp, domain.ErrAppAccessUnknown)
	c.Config.RBACEnabled = false
	check(domain.DescribeApp, nil)
	check(domain.RunApp, domain.ErrPrivateApp)
	s.w.Role = "editor"
	check(domain.RunApp, nil)
	for _, mode := range []string{"public", "sso_verified", "private", "private_all", "invalid"} {
		e.mode = mode
		outside := domain.OpenCaller{OAuth: &domain.OAuthBearer{}}
		err := c.authorizeOpenApp(t.Context(), &outside, domain.DescribeApp, "app")
		if (err == nil) != (mode == "public" || mode == "sso_verified") || mode == "invalid" && !errors.Is(err, domain.ErrAppAccessUnknown) {
			t.Fatal(mode, err)
		}
	}
}

func (s *openAppStore) OpenEndUser(ctx context.Context, tenant, app, session string) (string, error) {
	if tenant != "w" || app != "app" {
		return "", domain.ErrAppMissing
	}
	return "actor:" + session, nil
}

func TestOpenRuntimeActor(t *testing.T) {
	c, _, ee := openSubjectFixture()
	policy := domain.OpenPolicy{App: domain.RunApp, Personal: true, Resource: true}
	bound := domain.OpenCaller{Key: &domain.OpenKey{Tenant: "w", Token: "key-id"}}
	err := c.AuthorizeOpen(t.Context(), &bound, policy, "", "app", true)
	if err != nil || bound.App.EndUserID != "actor:resource-token:key-id" || bound.App.SessionID != "resource-token:key-id" {
		t.Fatal(err, bound.App)
	}
	member := domain.OpenCaller{Account: "member"}
	if err = c.AuthorizeOpen(t.Context(), &member, policy, "", "app", true); err != nil || member.App.EndUserID != "" {
		t.Fatal(err, member.App)
	}
	c.Config.Edition = "ENTERPRISE"
	ee.mode = "sso_verified"
	ext := domain.OpenCaller{OAuth: &domain.OAuthBearer{Email: "visitor@example.org"}}
	if err = c.authorizeOpenApp(t.Context(), &ext, domain.RunApp, "app"); err != nil {
		t.Fatal(err)
	}
	if err = c.mountOpenEndUser(t.Context(), &ext); err != nil || ext.App.EndUserID != "actor:visitor@example.org" {
		t.Fatal(err, ext.App)
	}
	ext.OAuth.Email = ""
	if err = c.mountOpenEndUser(t.Context(), &ext); err == nil {
		t.Fatal("empty external identity")
	}
}
