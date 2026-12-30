package transport_test

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/identity/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/crypto"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

type socialProvider struct{ domain.SocialIdentity }

func (p socialProvider) AuthorizationURL(provider, state string) (string, error) {
	if provider != "github" && provider != "google" {
		return "", domain.ErrSocialProvider
	}
	return "https://provider.example/" + provider + "?state=" + url.QueryEscape(state), nil
}
func (p socialProvider) Identity(_ context.Context, provider, code string) (domain.SocialIdentity, error) {
	if provider != "github" && provider != "google" {
		return domain.SocialIdentity{}, domain.ErrSocialProvider
	}
	if code != "accepted" {
		return domain.SocialIdentity{}, domain.ErrSocialDenied
	}
	return p.SocialIdentity, nil
}

func socialFixture(t *testing.T) *consoleFixture {
	t.Helper()
	f := mailFixture(t)
	f.auth.Config.SocialLogin = true
	f.auth.Social = socialProvider{domain.SocialIdentity{ID: "42", Name: "Test User", Email: "New@example.org"}}
	return f
}

func socialInput() usecase.SocialLogin {
	return usecase.SocialLogin{Provider: "github", Code: "accepted", BrowserLanguage: "zh-Hans", IP: "127.0.0.1"}
}

func TestSocialRegistration(t *testing.T) {
	f := socialFixture(t)
	ctx := t.Context()
	f.setup()
	cmd := socialInput()
	if out, err := f.auth.CompleteSocial(ctx, cmd); !errors.Is(err, domain.ErrLogin) || out.Tokens.Access != "" {
		t.Fatal(err)
	}
	f.auth.Config.AllowRegister = true
	if _, err := f.auth.CompleteSocial(ctx, cmd); !errors.Is(err, domain.ErrWorkspaceCreationDenied) {
		t.Fatal(err)
	}
	a, err := f.auth.Accounts.SocialAccount(ctx, "github", "42")
	if err != nil || a.Email != "new@example.org" || a.Status != "active" {
		t.Fatal(a, err)
	}
	f.auth.Config.AllowCreateWorkspace = true
	f.auth.Config.AllowRegister = false
	f.auth.Social = socialProvider{domain.SocialIdentity{ID: "42", Name: "Changed", Email: "Alice@example.org"}}
	out, err := f.auth.CompleteSocial(ctx, cmd)
	if err != nil || out.NewUser || out.Tokens.Access == "" || out.Tokens.CSRF == "" || out.Tokens.Refresh == "" {
		t.Fatal("existing user", err)
	}
	var valid bool
	if err = f.db.QueryRow(ctx, `select a.name='Test User' and a.interface_language='zh-Hans' and a.timezone='Asia/Shanghai' and
 a.email='new@example.org' and a.password is null and a.initialized_at is not null and a.last_login_ip='127.0.0.1' and
 j.role='owner' and t.name='Test User''s Workspace' from accounts a join tenant_account_joins j on a.id=j.account_id
 join tenants t on j.tenant_id=t.id where a.id=$1`, a.ID).Scan(&valid); err != nil || !valid {
		t.Fatal(valid, err)
	}
	pgtest.Exec(t, f.db, `update accounts set status='banned' where id=$1`, a.ID)
	if out, err := f.auth.CompleteSocial(ctx, cmd); !errors.Is(err, domain.ErrBanned) || out.Tokens.Access != "" {
		t.Fatal(err)
	}
}

func TestSocialConcurrentRegistration(t *testing.T) {
	f := socialFixture(t)
	f.auth.Config.AllowRegister = true
	f.auth.Config.AllowCreateWorkspace = true
	ctx := t.Context()
	type result struct {
		out usecase.SocialResult
		err error
	}
	const count = 8
	done := make(chan result, count)
	for i := range count {
		go func() {
			cmd := socialInput()
			if i%2 == 0 {
				cmd.Provider = "google"
			}
			out, err := f.auth.CompleteSocial(ctx, cmd)
			done <- result{out, err}
		}()
	}
	fresh := 0
	for range count {
		r := <-done
		if r.err != nil || r.out.Tokens.Access == "" {
			t.Errorf("concurrent login: %v", r.err)
		}
		if r.out.NewUser {
			fresh++
		}
	}
	var valid bool
	if err := f.db.QueryRow(ctx, `select (select count(*) from accounts)=1 and (select count(*) from tenant_account_joins)=1 and
 (select count(*) from account_integrates where open_id='42' and encrypted_token='')=2`).Scan(&valid); err != nil || !valid || fresh != 1 {
		t.Fatal("duplicate login", valid, fresh, err)
	}
}

func (f *consoleFixture) socialInvite() string {
	f.t.Helper()
	owner := f.setup()
	workspace := payload(f.expect("GET", "/identity", "", owner, 200))["tenant"].(string)
	id := uuid.NewString()
	pgtest.Exec(f.t, f.db, `insert into accounts(id,email,name,status) values($1,'guest@example.org','Guest','pending')`, id)
	key := "isolated:member_invite:token:link"
	f.redis.Set(key, fmt.Sprintf(`{"account_id":%q,"workspace_id":%q,"email":"guest@example.org","role":"editor","requires_setup":true}`, id, workspace))
	f.redis.SetTTL(key, time.Hour)
	return id
}

func TestSocialInvitation(t *testing.T) {
	f := socialFixture(t)
	ctx := t.Context()
	id := f.socialInvite()
	invite := "missing"
	cmd := socialInput()
	cmd.Invite = &invite
	if _, err := f.auth.CompleteSocial(ctx, cmd); !errors.Is(err, domain.ErrInvite) {
		t.Fatal(err)
	}
	invite = "link"
	if _, err := f.auth.CompleteSocial(ctx, cmd); !errors.Is(err, domain.ErrEmailMismatch) {
		t.Fatal(err)
	}
	f.auth.Social = socialProvider{domain.SocialIdentity{ID: "42", Email: "Guest@example.org"}}
	result, err := f.auth.CompleteSocial(ctx, cmd)
	if err != nil || result.NewUser || result.Tokens.Access == "" {
		t.Fatal(err)
	}
	a, err := f.auth.Accounts.SocialAccount(ctx, "github", "42")
	if err != nil || a.ID != id || a.Status != "active" || !f.redis.Exists("isolated:member_invite:token:link") {
		t.Fatal(a, err)
	}
	if active, err := f.auth.Accounts.HasActiveWorkspace(ctx, id); active || err != nil {
		t.Fatal(active, err)
	}
	if err = f.auth.Accounts.CompleteSocialLogin(ctx, a, "github", "replaced", cmd.IP, true); !errors.Is(err, domain.ErrSocialClaim) {
		t.Fatal(err)
	}
}

func TestSocialAccountOnly(t *testing.T) {
	f := socialFixture(t)
	f.auth.Config.AllowRegister = true
	f.auth.Config.AllowCreateWorkspace = true
	cmd := socialInput()
	cmd.EndUser = true
	ctx := t.Context()
	out, err := f.auth.CompleteSocial(ctx, cmd)
	if err != nil || !out.NewUser || out.Tokens.Refresh == "" {
		t.Fatal(err)
	}
	a, err := f.auth.Accounts.SocialAccount(ctx, "github", "42")
	if err != nil || a.Status != "uninitialized" {
		t.Fatal(a, err)
	}
	if active, err := f.auth.Accounts.HasActiveWorkspace(ctx, a.ID); active || err != nil {
		t.Fatal(err)
	}
	f.auth.Config.Edition = "CLOUD"
	cmd.EndUser = false
	if out, err = f.auth.CompleteSocial(ctx, cmd); err != nil || out.NewUser {
		t.Fatal(err)
	}
	a, err = f.auth.Accounts.SocialAccount(ctx, "github", "42")
	if err != nil || a.Status != "active" {
		t.Fatal(a, err)
	}
	if active, err := f.auth.Accounts.HasActiveWorkspace(ctx, a.ID); !active || err != nil {
		t.Fatal(err)
	}
}

func TestSocialPersonalSession(t *testing.T) {
	f := socialFixture(t)
	f.auth.Config.AllowRegister = true
	ctx := t.Context()
	cmd := socialInput()
	cmd.EndUser = true
	out, err := f.auth.CompleteSocial(ctx, cmd)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = f.auth.PersonalSession(ctx, out.Tokens.Access); !errors.Is(err, domain.ErrSession) {
		t.Fatal("disabled", err)
	}
	f.auth.Config.WebappAccountLogin = true
	proof, expiry, err := f.auth.PersonalSession(ctx, out.Tokens.Access)
	if err != nil {
		t.Fatal(err)
	}
	verify := func(token string) map[string]any {
		t.Helper()
		claims, err := crypto.VerifyHS256JWT(token, f.auth.Config.SecretKey, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return claims
	}
	a, p := verify(out.Tokens.Access), verify(proof)
	if p["token_source"] != "webapp_account_login" || p["auth_type"] != "internal" || p["sub"] != "Web API Account Login" || p["exp"] != a["exp"] || p["exp"] != float64(expiry.Unix()) || p["user_id"] != a["user_id"] {
		t.Fatal("incorrect portal identity")
	}
	var first time.Time
	if err := f.db.QueryRow(ctx, `select be_end_user_at from accounts where id=$1 and status='uninitialized'`, p["user_id"]).Scan(&first); err != nil {
		t.Fatal(err)
	}
	if _, _, err = f.auth.PersonalSession(ctx, proof); !errors.Is(err, domain.ErrSession) {
		t.Fatal("accepted Web proof as Console session")
	}
	if _, _, err = f.auth.PersonalSession(ctx, out.Tokens.Access); err != nil {
		t.Fatal(err)
	}
	var second time.Time
	if err := f.db.QueryRow(ctx, `select be_end_user_at from accounts where id=$1`, p["user_id"]).Scan(&second); err != nil || !first.Equal(second) {
		t.Fatal(err, first, second)
	}
}
