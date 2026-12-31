package transport_test

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/commercial/httpclient"
	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/identity/repo"
	"github.com/langgenius/dify/go-api/internal/identity/transport"
	"github.com/langgenius/dify/go-api/internal/identity/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/platform/crypto"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

const testPassword = "Test123456!"
const setupJSON = `{"name":"Alice","email":"Alice@example.org","password":"Test123456!","language":"zh-Hans"}`

type consoleFixture struct {
	t     *testing.T
	auth  *usecase.Console
	db    *pgxpool.Pool
	redis *miniredis.Miniredis
	mux   *http.ServeMux
}

func fixture(t *testing.T) *consoleFixture {
	t.Helper()
	db := pgtest.Open(t)
	cache := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: cache.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	cfg := config.Config{Edition: "COMMUNITY", SecretKey: "test-only", PasswordPepper: "local",
		Console: config.Console{ConsoleWebURL: "https://studio.example.org", ConsoleAPIURL: "https://studio.example.org", RedisPrefix: "isolated", StoragePath: t.TempDir(), AccessTTL: time.Hour, RefreshTTL: 30 * 24 * time.Hour, PasswordLogin: true, LoginLockout: 24 * time.Hour, PublicAccess: true, Marketplace: true}}
	saas, enterprise, err := httpclient.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	auth := &usecase.Console{Config: cfg, Accounts: repo.New(db, cfg.StoragePath), Sessions: repo.NewSessions(rdb, cfg.RedisPrefix), SaaS: saas, Enterprise: enterprise}
	mux := httpserver.NewMux()
	routes := transport.Console{Auth: auth}
	routes.Register(mux)
	mux.HandleFunc("GET /identity", routes.Required(func(w http.ResponseWriter, r *http.Request) {
		s, ok := domain.Console(r.Context())
		if !ok {
			t.Error("missing authenticated account")
		}
		httpserver.WriteJSON(w, 200, map[string]string{"account": s.AccountID, "tenant": s.ID, "role": s.Role})
	}))
	return &consoleFixture{t, auth, db, cache, mux}
}

type cookies map[string]string

func collect(w *httptest.ResponseRecorder) cookies {
	values := cookies{}
	for _, c := range w.Result().Cookies() {
		values[c.Name] = c.Value
	}
	return values
}

func (f *consoleFixture) send(method, path, body string, jar cookies, csrf bool) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "https://studio.example.org"+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for name, value := range jar {
		req.AddCookie(&http.Cookie{Name: name, Value: value})
	}
	if csrf {
		req.Header.Set("X-CSRF-Token", jar[f.auth.Config.CookieName("csrf_token")])
	}
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, req)
	return w
}
func (f *consoleFixture) expect(method, path, body string, jar cookies, status int) *httptest.ResponseRecorder {
	f.t.Helper()
	w := f.send(method, path, body, jar, true)
	if w.Code != status {
		f.t.Fatalf("%s %s: want %d, got %d %s", method, path, status, w.Code, w.Body)
	}
	return w
}
func payload(w *httptest.ResponseRecorder) map[string]any {
	var data map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &data); err != nil {
		return nil
	}
	return data
}
func loginJSON(password string) string {
	return fmt.Sprintf(`{"email":"Alice@example.org","password":%q}`, base64.StdEncoding.EncodeToString([]byte(password)))
}
func (f *consoleFixture) setup() cookies {
	f.t.Helper()
	f.expect("POST", "/console/api/setup", setupJSON, nil, 201)
	return collect(f.expect("POST", "/console/api/login", loginJSON(testPassword), nil, 200))
}

func TestConsoleSessionLifecycle(t *testing.T) {
	f := fixture(t)
	cfg := &f.auth.Config
	cfg.InitPassword = "initial"
	const initURL = "/console/api/init"
	const setup = "/console/api/setup"
	const login = "/console/api/login"
	const refresh = "/console/api/refresh-token"
	const logout = "/console/api/logout"
	const accessName = "__Host-access_token"
	const refreshName = "__Host-refresh_token"
	const csrfName = "__Host-csrf_token"
	if payload(f.expect("GET", setup, "", nil, 200))["step"] != "not_started" {
		t.Fatal("premature setup")
	}
	f.expect("POST", setup, setupJSON, nil, 401)
	f.expect("POST", initURL, `{"password":"wrong"}`, nil, 401)
	initCookie := collect(f.expect("POST", initURL, `{"password":"initial"}`, nil, 201))
	if payload(f.expect("GET", initURL, "", initCookie, 200))["status"] != "finished" {
		t.Fatal("init authorization lost")
	}
	var wg sync.WaitGroup
	var created atomic.Int32
	for range 4 {
		wg.Go(func() {
			w := f.send("POST", setup, setupJSON, initCookie, false)
			if w.Code == 201 {
				created.Add(1)
			} else if w.Code != 403 {
				t.Errorf("setup error %d %s", w.Code, w.Body)
			}
		})
	}
	wg.Wait()
	if created.Load() != 1 {
		t.Fatalf("setup committed %d times", created.Load())
	}
	if payload(f.expect("GET", setup, "", nil, 200))["setup_at"] == nil {
		t.Fatal("missing setup timestamp")
	}
	f.expect("POST", setup, setupJSON, nil, 403)
	var accountID, workspace, workspaceKey, instance, instanceKey string
	if err := f.db.QueryRow(t.Context(), `SELECT a.id,t.id,t.encrypt_public_key,s.instance_id,s.deployment_credential_key_ref
        FROM accounts a CROSS JOIN tenants t CROSS JOIN dify_setups s`).Scan(&accountID, &workspace, &workspaceKey, &instance, &instanceKey); err != nil {
		t.Fatal(err)
	}
	keys := crypto.CredentialKeys{Root: cfg.StoragePath}
	for _, tc := range []struct {
		id, key    string
		deployment bool
	}{{workspace, workspaceKey, false}, {instance, instanceKey, true}} {
		key, err := keys.Load(t.Context(), tc.id, tc.deployment, tc.key)
		if err != nil || key.N.BitLen() != 2048 {
			t.Fatalf("key load: %v", err)
		}
		if _, err := keys.Create(t.Context(), tc.id, tc.deployment); err == nil {
			t.Fatal("existing key overwritten")
		}
	}
	if workspaceKey == instanceKey {
		t.Fatal("installation reused tenant key")
	}
	for range 6 {
		f.expect("POST", login, loginJSON("wrong"), nil, 401)
	}
	f.expect("POST", login, loginJSON(testPassword), nil, 429)
	f.redis.FastForward(cfg.LoginLockout)
	w := f.expect("POST", login, loginJSON(testPassword), nil, 200)
	if w.Header().Get("Cache-Control") != "no-store" || payload(w)["result"] != "success" {
		t.Fatalf("login response %s", w.Body)
	}
	jar := collect(w)
	if len(jar) != 3 || len(jar[refreshName]) != 128 {
		t.Fatal("login cookie set")
	}
	for _, cookie := range w.Result().Cookies() {
		ttl := cfg.AccessTTL
		if cookie.Name == refreshName {
			ttl = cfg.RefreshTTL
		}
		if !cookie.Secure || cookie.Domain != "" || cookie.Path != "/" || cookie.SameSite != http.SameSiteLaxMode || cookie.HttpOnly == (cookie.Name == csrfName) || cookie.MaxAge != int(ttl.Seconds()) {
			t.Errorf("bad attributes for %s", cookie.Name)
		}
	}
	claims, err := crypto.VerifyHS256JWT(jar[accessName], cfg.SecretKey, time.Now())
	if err != nil || claims["user_id"] != accountID || claims["iss"] != "COMMUNITY" || claims["sub"] != "Console API Passport" {
		t.Fatal("invalid access claims")
	}
	if f.send("GET", "/identity", "", jar, false).Code != 401 {
		t.Fatal("GET without CSRF header")
	}
	wrong, _ := crypto.IssueHS256JWT(map[string]any{"sub": account, "exp": time.Now().Add(time.Hour).Unix()}, cfg.SecretKey)
	f.expect("GET", "/identity", "", cookies{accessName: jar[accessName], csrfName: wrong}, 401)
	for _, claims := range []map[string]any{
		{"sub": "Console API Passport", "iss": "COMMUNITY", "user_id": accountID, "exp": time.Now().Unix()},
		{"sub": "Web API Passport", "iss": "COMMUNITY", "user_id": accountID, "exp": time.Now().Add(time.Hour).Unix()},
		{"sub": "Console API Passport", "iss": "COMMUNITY", "user_id": accountID},
		{"sub": "Console API Passport", "iss": "OTHER", "user_id": accountID, "exp": time.Now().Add(time.Hour).Unix()},
	} {
		invalid, _ := crypto.IssueHS256JWT(claims, cfg.SecretKey)
		f.expect("GET", "/identity", "", cookies{accessName: invalid, csrfName: jar[csrfName]}, 401)
	}
	id := payload(f.expect("GET", "/identity", "", jar, 200))
	if id["account"] != accountID || id["tenant"] != workspace || id["role"] != "owner" {
		t.Fatalf("identity %v", id)
	}
	results := make(chan cookies, 12)
	for range 12 {
		wg.Go(func() {
			w := f.send("POST", refresh, "{}", jar, false)
			if w.Code == 200 {
				results <- collect(w)
			} else if w.Code != 401 {
				t.Errorf("unexpected refresh status %d", w.Code)
			}
		})
	}
	wg.Wait()
	if len(results) != 1 {
		t.Fatalf("refresh token used %d times", len(results))
	}
	rotated := <-results
	if rotated[refreshName] == "" || rotated[refreshName] == jar[refreshName] {
		t.Fatal("no token rotation")
	}
	f.expect("POST", refresh, "{}", jar, 401)
	f.expect("GET", "/identity", "", rotated, 200)
	newer := collect(f.expect("POST", login, loginJSON(testPassword), nil, 200))
	w = f.expect("POST", logout, "{}", rotated, 200)
	if len(w.Result().Cookies()) != 4 {
		t.Fatal("logout incomplete")
	}
	for _, cookie := range w.Result().Cookies() {
		if cookie.Value != "" || cookie.Expires.Unix() != 0 {
			t.Error("cookie survived logout")
		}
	}
	f.expect("POST", refresh, "{}", rotated, 401)
	if current, _ := f.redis.Get("isolated:account_refresh_token:" + accountID); current != newer[refreshName] {
		t.Fatal("logout invalidated later session")
	}
	pgtest.Exec(t, f.db, "UPDATE accounts SET status='banned' WHERE id=$1", accountID)
	f.expect("GET", "/identity", "", newer, 401)
	f.expect("POST", refresh, "{}", newer, 401)
	f.expect("POST", login, loginJSON(testPassword), nil, 400)
	pgtest.Exec(t, f.db, "UPDATE accounts SET status='active' WHERE id=$1", accountID)
	pgtest.Exec(t, f.db, "UPDATE tenants SET status='archive' WHERE id=$1", workspace)
	f.expect("GET", "/identity", "", newer, 401)
	f.expect("POST", refresh, "{}", newer, 401)
	if data := payload(f.expect("POST", login, loginJSON(testPassword), nil, 200)); data["result"] != "fail" {
		t.Fatal("no workspace admitted")
	}
	pgtest.Exec(t, f.db, "UPDATE tenants SET status='normal' WHERE id=$1", workspace)
	f.redis.FastForward(cfg.RefreshTTL)
	f.expect("POST", refresh, "{}", newer, 401)
	cfg.CookieDomain = "example.org"
	w = f.expect("POST", login, loginJSON(testPassword), nil, 200)
	for _, cookie := range w.Result().Cookies() {
		if cookie.Domain != "example.org" || strings.HasPrefix(cookie.Name, "__Host-") {
			t.Error("shared-domain cookie mismatch")
		}
	}
}

func TestInvitationAcceptance(t *testing.T) {
	f := fixture(t)
	owner := f.setup()
	workspace := payload(f.expect("GET", "/identity", "", owner, 200))["tenant"].(string)
	pgtest.Exec(t, f.db, "INSERT INTO accounts(id,email,name,status) VALUES ($1,'guest@example.org','Guest','pending')", account)
	const source = "isolated:member_invite:token:link"
	state := "isolated:member_invite:subject:" + workspace + ":" + account + ":state"
	if err := f.redis.Set(source, fmt.Sprintf(`{"account_id":%q,"workspace_id":%q,"email":"guest@example.org","role":"editor","requires_setup":true}`, account, workspace)); err != nil {
		t.Error(err)
	}
	f.redis.SetTTL(source, time.Hour)
	if err := f.redis.Set(state, "revoked"); err != nil {
		t.Error(err)
	}
	const check = "/console/api/activate/check?token=link"
	const activate = "/console/api/activate"
	const body = `{"token":"link","name":"Invited","interface_language":"en-US","timezone":"America/New_York"}`
	if payload(f.expect("GET", check, "", nil, 200))["is_valid"] != false {
		t.Fatal("revoked invitation")
	}
	if err := f.redis.Set(state, "link"); err != nil {
		t.Error(err)
	}
	f.redis.SetTTL(state, time.Hour)
	if payload(f.expect("GET", check, "", owner, 200))["is_valid"] != true {
		t.Fatal("active invitation")
	}
	f.expect("POST", activate, body, owner, 403)
	login := fmt.Sprintf(`{"email":"guest@example.org","password":%q,"invite_token":"link"}`, base64.StdEncoding.EncodeToString([]byte(testPassword)))
	invited := collect(f.expect("POST", "/console/api/login", login, nil, 200))
	if len(invited) != 3 {
		t.Fatal("invitation session missing")
	}
	f.expect("GET", "/identity", "", invited, 401)
	if p := payload(f.expect("GET", check, "", invited, 200)); p["data"].(map[string]any)["is_current_account"] != true {
		t.Fatal("wrong invitation subject")
	}
	f.expect("POST", activate, `{"token":"link"}`, invited, 403)
	pgtest.Exec(t, f.db, "INSERT INTO knowledge_fs_control_spaces(id,tenant_id,owner_account_id,provisioning_key,state,knowledge_space_id) VALUES(gen_random_uuid(),$1,$2,'space','active',gen_random_uuid())", workspace, account)
	pgtest.Exec(t, f.db, "INSERT INTO knowledge_fs_authorization_revisions(tenant_id,control_space_id,membership_epoch) SELECT tenant_id,id,2 FROM knowledge_fs_control_spaces WHERE tenant_id=$1", workspace)
	var accepted atomic.Int32
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() {
			w := f.send("POST", activate, body, invited, true)
			if w.Code == 200 {
				accepted.Add(1)
			} else if w.Code != 403 {
				t.Errorf("activation %d %s", w.Code, w.Body)
			}
		})
	}
	wg.Wait()
	if accepted.Load() != 1 {
		t.Fatalf("accepted %d invitations", accepted.Load())
	}
	var epoch int64
	if err := f.db.QueryRow(t.Context(), "SELECT membership_epoch FROM knowledge_fs_authorization_revisions WHERE tenant_id=$1", workspace).Scan(&epoch); err != nil || epoch != 3 {
		t.Fatal("membership epoch", epoch, err)
	}
	f.expect("POST", activate, body, invited, 403)
	if p := payload(f.expect("GET", "/identity", "", invited, 200)); p["account"] != account || p["role"] != "editor" || p["tenant"] != workspace {
		t.Fatalf("invitation membership %v", p)
	}
	if _, err := f.redis.Get(source); err == nil {
		t.Fatal("source survived activation")
	}
}

func TestConsoleBootstrap(t *testing.T) {
	f := fixture(t)
	jar := f.setup()
	const api = "/console/api/"
	const profile = api + "account/profile"
	const summary = api + "workspaces/current/summary"
	const permissions = api + "workspaces/current/rbac/my-permissions"
	const switchURL = api + "workspaces/switch"
	const workspaces = api + "workspaces"
	const features = api + "features"
	const initURL = api + "account/init"
	responses := make([]map[string]any, 5)
	var wg sync.WaitGroup
	for idx, path := range []string{profile, summary, permissions, features, workspaces} {
		wg.Go(func() {
			res := f.send("GET", path, "", jar, true)
			if res.Code != 200 {
				t.Errorf("bootstrap %s: %d", path, res.Code)
				return
			}
			responses[idx] = payload(res)
		})
	}
	wg.Wait()
	p, info, perms, flags, list := responses[0], responses[1], responses[2], responses[3], responses[4]
	id := p["id"].(string)
	first := info["id"].(string)
	if p["email"] != "alice@example.org" || p["timezone"] != "Asia/Shanghai" || p["has_owned_tenant"] != true || p["has_tenant"] != true || p["is_password_set"] != true || p["last_login_at"] == nil || p["avatar_url"] != nil {
		t.Fatal(p)
	}
	for _, key := range []string{"password", "password_salt", "normalized_email", "encrypt_public_key"} {
		if _, ok := p[key]; ok {
			t.Fatalf("internal field %s exposed", key)
		}
	}
	if info["plan"] != nil || info["credits"] != nil || info["role"] != "owner" || info["name"] != "Alice's Workspace" {
		t.Fatalf("workspace %v", info)
	}
	if flags["billing"].(map[string]any)["subscription"].(map[string]any)["plan"] != "sandbox" || flags["plugin_debug_enabled"] != true || flags["api_rate_limit"].(map[string]any)["limit"] != float64(-1) {
		t.Fatal(flags)
	}
	if len(perms["workspace"].(map[string]any)["permission_keys"].([]any)) != 37 || len(list["workspaces"].([]any)) != 1 {
		t.Fatal("owner workspace or grants")
	}
	if got := payload(f.expect("GET", features+"/vector-space", "", jar, 200)); got["limit"] != float64(-1) {
		t.Fatal(got)
	}
	if p := payload(f.expect("PATCH", profile, `{"name":"Updated","timezone":"Europe/Berlin","interface_theme":"dark","interface_language":"de-DE"}`, jar, 200)); p["name"] != "Updated" || p["timezone"] != "Europe/Berlin" || p["interface_theme"] != "dark" || p["email"] != "alice@example.org" {
		t.Fatal(p)
	}
	f.expect("PATCH", profile, `{"email":"changed@example.org"}`, jar, 422)
	f.expect("PATCH", profile, `{"name":null}`, jar, 422)
	f.expect("PATCH", profile, fmt.Sprintf(`{"avatar":%q}`, appA), jar, 400)
	pgtest.Exec(t, f.db, "INSERT INTO tenants(id,name) VALUES($1,'second'),($2,'not joined')", tenant, other)
	pgtest.Exec(t, f.db, "INSERT INTO tenant_account_joins(tenant_id,account_id,role) VALUES($1,$2,'normal')", tenant, id)
	choose := func(value string) string { return fmt.Sprintf(`{"tenant_id":%q}`, value) }
	f.expect("POST", switchURL, choose(other), jar, 403)
	if payload(f.expect("GET", summary, "", jar, 200))["id"] != first {
		t.Fatal("unauthorized switch changed current workspace")
	}
	w := f.expect("POST", switchURL, choose(tenant), jar, 200)
	if got := payload(w)["new_tenant"].(map[string]any); got["id"] != tenant || got["role"] != "normal" {
		t.Fatal(got)
	}
	if len(payload(f.expect("GET", permissions, "", jar, 200))["workspace"].(map[string]any)["permission_keys"].([]any)) != 7 {
		t.Fatal("retained owner grants after switch")
	}
	for idx := range 8 {
		wg.Go(func() {
			target := first
			if idx%2 == 0 {
				target = tenant
			}
			if got := f.send("POST", switchURL, choose(target), jar, true); got.Code != 200 {
				t.Errorf("concurrent switch %d", got.Code)
			}
		})
	}
	wg.Wait()
	var n int
	if err := f.db.QueryRow(t.Context(), "SELECT count(*) FROM tenant_account_joins WHERE account_id=$1 AND current", id).Scan(&n); err != nil || n != 1 {
		t.Fatalf("current workspaces %d: %v", n, err)
	}
	f.expect("POST", switchURL, choose(tenant), jar, 200)
	pgtest.Exec(t, f.db, "UPDATE tenants SET status='archive' WHERE id=$1", tenant)
	if payload(f.expect("GET", summary, "", jar, 200))["id"] != first {
		t.Fatal("archived workspace did not fall back")
	}
	f.expect("POST", switchURL, choose(tenant), jar, 403)
	pgtest.Exec(t, f.db, "UPDATE accounts SET status='uninitialized' WHERE id=$1", id)
	f.expect("GET", profile, "", jar, 400)
	f.auth.Config.BillingEnabled = true
	pgtest.Exec(t, f.db, "INSERT INTO invitation_codes (batch,code) VALUES('test','one')")
	f.expect("POST", initURL, `{"interface_language":"zh-Hans","timezone":"Asia/Shanghai","invitation_code":"wrong"}`, jar, 400)
	f.expect("GET", profile, "", jar, 400)
	f.expect("POST", initURL, `{"interface_language":"zh-Hans","timezone":"Asia/Shanghai","invitation_code":"one"}`, jar, 200)
	var usedBy string
	if err := f.db.QueryRow(t.Context(), "SELECT used_by_account_id FROM invitation_codes WHERE status='used' AND used_by_tenant_id=$1", first).Scan(&usedBy); err != nil || usedBy != id {
		t.Fatalf("invitation %s %v", usedBy, err)
	}
	f.auth.Config.BillingEnabled = false
	const pass = api + "account/password"
	f.expect("POST", pass, `{"password":"bad","new_password":"Change345","repeat_new_password":"Change345"}`, jar, 400)
	f.expect("POST", pass, `{"password":"Test123456!","new_password":"Change345","repeat_new_password":"Change345"}`, jar, 200)
	f.expect("POST", api+"login", loginJSON(testPassword), nil, 401)
	f.expect("POST", api+"login", loginJSON("Change345"), nil, 200)
}
func TestVectorSpaceFeatureUsesWholeMB(t *testing.T) {
	f := fixture(t)
	jar := f.setup()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, `{"size":1.875,"limit":"60","usage_unknown":true}`)
	}))
	defer srv.Close()
	port, _, err := httpclient.New(config.Config{Edition: "CLOUD", BillingAPIURL: srv.URL, BillingAPISecretKey: "local"})
	if err != nil {
		t.Fatal(err)
	}
	f.auth.SaaS = port
	value := payload(f.expect("GET", "/console/api/features/vector-space", "", jar, 200))
	if value["size"] != float64(1) || value["limit"] != float64(60) || value["usage_unknown"] != true {
		t.Fatal(value)
	}
}
