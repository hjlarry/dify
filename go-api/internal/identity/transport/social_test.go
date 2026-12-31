package transport_test

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http/httptest"
	"net/url"
	"strings"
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
	if err := f.redis.Set(key, fmt.Sprintf(`{"account_id":%q,"workspace_id":%q,"email":"guest@example.org","role":"editor","requires_setup":true}`, id, workspace)); err != nil {
		f.t.Error(err)
	}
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

const socialStart = "/console/api/oauth/login/github"
const socialCallback = "/console/api/oauth/authorize/github"

func (f *consoleFixture) socialStart(query string) (string, cookies) {
	f.t.Helper()
	w := f.expect("GET", socialStart+query, "", nil, 302)
	u, err := w.Result().Location()
	if err != nil || u.Host != "provider.example" || w.Header().Get("Cache-Control") != "no-store" {
		f.t.Fatal("provider redirect", err)
	}
	state := u.Query().Get("state")
	if !strings.HasPrefix(state, "account_oauth.") {
		f.t.Fatal("unsigned state")
	}
	jar := collect(w)
	if len(jar) != 1 {
		f.t.Fatal("incorrect state cookie count")
	}
	return socialCallback + "?code=accepted&state=" + url.QueryEscape(state), jar
}

func (f *consoleFixture) socialSuccess(callback string, jar cookies, dest string) *httptest.ResponseRecorder {
	f.t.Helper()
	w := f.expect("GET", callback, "", jar, 302)
	if got := w.Header().Get("Location"); got != dest || w.Header().Get("Cache-Control") != "no-store" {
		f.t.Fatalf("got %s want %s", got, dest)
	}
	values := collect(w)
	for _, name := range []string{"access_token", "refresh_token", "csrf_token"} {
		if values[f.auth.Config.CookieName(name)] == "" {
			f.t.Fatalf("missing %s", name)
		}
	}
	for name := range jar {
		if value, ok := values[name]; !ok || value != "" {
			f.t.Fatal("nonce not cleared")
		}
	}
	return w
}

func TestSocialHTTP(t *testing.T) {
	f := socialFixture(t)
	cfg := &f.auth.Config
	f.expect("GET", socialStart, "", nil, 401)
	f.setup()
	cfg.SocialLogin = false
	for _, path := range []string{socialStart, socialCallback} {
		f.expect("GET", path, "", nil, 403)
	}
	cfg.SocialLogin = true
	cfg.AllowRegister = true
	cfg.AllowCreateWorkspace = true
	cfg.ConsoleWebURL += "/studio"
	f.expect("GET", socialStart+"?mode=unknown", "", nil, 422)
	f.expect("GET", socialCallback, "", nil, 422)
	for _, path := range []string{"/console/api/oauth/login/other", "/console/api/oauth/authorize/other?code=x"} {
		if p := payload(f.expect("GET", path, "", nil, 400)); p["error"] != "Invalid provider" {
			t.Fatal(p)
		}
	}
	callback, jar := f.socialStart("?language=zh-Hans&timezone=Asia%2FTokyo&redirect_url=" + url.QueryEscape("/apps?type=workflow#top"))
	f.expect("GET", callback, "", nil, 400)
	f.expect("GET", socialCallback+"?code=accepted", "", jar, 400)
	f.expect("GET", callback+"bad", "", jar, 400)
	f.expect("GET", strings.Replace(callback, "github", "google", 1), "", jar, 400)
	w := f.socialSuccess(callback, jar, cfg.ConsoleWebURL+"/apps?type=workflow&oauth_new_user=true#top")
	current := payload(f.expect("GET", "/identity", "", collect(w), 200))
	if current["role"] != "owner" {
		t.Fatal(current)
	}
	var valid bool
	if err := f.db.QueryRow(t.Context(), `select interface_language='zh-Hans' and timezone='Asia/Tokyo' and be_end_user_at is null from accounts where id=$1`, current["account"]).Scan(&valid); err != nil || !valid {
		t.Fatal(valid, err)
	}
	old := base64.RawURLEncoding.EncodeToString([]byte(`{"redirect_url":"https://untrusted.example/"}`))
	w = f.socialSuccess(socialCallback+"?code=accepted&state="+old, nil, cfg.ConsoleWebURL+"?oauth_new_user=false")
	if got := payload(f.expect("GET", "/identity", "", collect(w), 200)); got["account"] != current["account"] {
		t.Fatal("changed user", got)
	}
}

func TestSocialHTTPInvitation(t *testing.T) {
	f := socialFixture(t)
	id := f.socialInvite()
	query := "?invite_token=link&redirect_url=%2Fapps"
	callback, jar := f.socialStart(query)
	w := f.expect("GET", callback, "", jar, 302)
	dest, err := w.Result().Location()
	if err != nil || dest.Path != "/signin" || dest.Query().Get("invite_token") != "link" || dest.Query().Get("redirect_url") != "https://studio.example.org/apps" || !strings.Contains(dest.Query().Get("message"), "another account") {
		t.Fatal(dest, err)
	}
	if cookies := w.Result().Cookies(); len(cookies) != 1 || cookies[0].MaxAge != -1 {
		t.Fatal("expected only expired nonce")
	}
	f.auth.Social = socialProvider{domain.SocialIdentity{ID: "guest", Email: "guest@example.org"}}
	callback, jar = f.socialStart(query)
	f.socialSuccess(callback, jar, "https://studio.example.org/signin/invite-settings?invite_token=link")
	if active, err := f.auth.Accounts.HasActiveWorkspace(t.Context(), id); active || err != nil {
		t.Fatal("accepted invitation", active, err)
	}
}

func TestSocialHTTPPortal(t *testing.T) {
	f := socialFixture(t)
	f.setup()
	cfg := &f.auth.Config
	cfg.AppWebURL = "https://portal.example/app"
	cfg.ConsoleWebURL += "/ui"
	cfg.AllowRegister = true
	cfg.AllowCreateWorkspace = true
	const mode = "?mode=end_user"
	challenge := strings.Repeat("c", 43)
	f.expect("GET", socialStart+mode, "", nil, 403)
	cfg.WebappAccountLogin = true
	f.expect("GET", socialStart+mode+"&invite_token=x", "", nil, 400)
	for _, q := range []string{"?code_challenge=" + challenge, mode + "&code_challenge=bad", mode + "&redirect_url=%2Fchat%2Fx&code_challenge=" + challenge} {
		f.expect("GET", socialStart+q, "", nil, 422)
	}
	callback, jar := f.socialStart(mode + "&redirect_url=/connections/github&code_challenge=" + challenge)
	cfg.WebappAccountLogin = false
	f.expect("GET", callback, "", jar, 403)
	cfg.WebappAccountLogin = true
	dest := cfg.ConsoleWebURL + "/signin?is_end_user=1&redirect_url=%2Fconnections%2Fgithub&code_challenge=" + challenge
	w := f.expect("GET", strings.Replace(callback, "accepted", "denied", 1), "", jar, 302)
	if got := w.Header().Get("Location"); got != dest+"&message=OAuth+authorization+failed" {
		t.Fatal(got)
	}
	callback, jar = f.socialStart(mode + "&redirect_url=/connections/github&code_challenge=" + challenge)
	w = f.socialSuccess(callback, jar, dest+"&oauth_new_user=true")
	if _, ok := collect(w)[cfg.CookieName("webapp_access_token")]; ok {
		t.Fatal("bypassed verifier")
	}
	a, err := f.auth.Accounts.SocialAccount(t.Context(), "github", "42")
	if err != nil || a.Status != "uninitialized" {
		t.Fatal(a, err)
	}
	for _, domain := range []string{"unrelated.example", "example.org"} {
		cfg.CookieDomain = domain
		callback, jar = f.socialStart(mode + "&redirect_url=%2Fchat%2Ftest")
		w = f.socialSuccess(callback, jar, cfg.AppWebURL+"/my-apps")
		found := false
		for _, cookie := range w.Result().Cookies() {
			if cookie.Name == cfg.CookieName("webapp_access_token") {
				found = true
				if !cookie.HttpOnly || !cookie.Secure || cookie.Expires.IsZero() || cookie.Path != "/" || cookie.Domain == "unrelated.example" || domain == "example.org" && cookie.Domain != domain {
					t.Fatal("personal cookie scope")
				}
			}
		}
		if !found {
			t.Fatal("missing personal cookie")
		}
	}
	if active, err := f.auth.Accounts.HasActiveWorkspace(t.Context(), a.ID); active || err != nil {
		t.Fatal(active, err)
	}
}
