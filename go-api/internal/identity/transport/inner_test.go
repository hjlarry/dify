package transport_test

import (
	"context"
	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"

	"github.com/langgenius/dify/go-api/internal/identity/transport"
)

func TestAdministrativeInnerAPI(t *testing.T) {
	f := fixture(t)
	c := transport.Console{Auth: f.auth}
	guard := c.Inner(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })
	check := func(status int, reason string, keys ...string) {
		t.Helper()
		r := httptest.NewRequest("POST", "/inner/api/enterprise/workspace", nil)
		for _, k := range keys {
			r.Header.Add("X-Inner-Api-Key", k)
		}
		w := httptest.NewRecorder()
		guard(w, r)
		if w.Code != status || reason != "" && payload(w)["code"] != reason {
			t.Fatalf("wanted %d %s got %d %s", status, reason, w.Code, w.Body)
		}
	}
	cfg := &f.auth.Config
	cfg.InitPassword = "init"
	check(401, "not_init_validated")
	cfg.InitPassword = ""
	check(401, "not_setup")
	cfg.Edition = "CLOUD"
	cfg.PluginInnerKey = "plugin"
	check(404, "not_found")
	cfg.InnerAPI = true
	check(401, "inner_api_unauthorized", "")
	cfg.InnerAPIKey = "admin"
	check(401, "inner_api_unauthorized")
	check(401, "inner_api_unauthorized", "plugin")
	check(401, "inner_api_unauthorized", "admin", "admin")
	check(204, "", "admin")
	cfg.Edition = "COMMUNITY"
	f.setup()
	check(204, "", "admin")
}

func (f *consoleFixture) adminRequest(method, path, body string, status int) *httptest.ResponseRecorder {
	f.t.Helper()
	r := httptest.NewRequest(method, "/inner/api/"+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Inner-Api-Key", "administrative")
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, r)
	if w.Code != status {
		f.t.Fatalf("%s %s got %d want %d", method, path, w.Code, status)
	}
	return w
}

type resetUnavailable struct{ domain.Sessions }

func (resetUnavailable) Reset(context.Context, string) error { return domain.ErrUnavailable }

func TestInnerPasswordReset(t *testing.T) {
	f := fixture(t)
	cfg := &f.auth.Config
	id := uuid.NewString()
	reset := func(body string, status int) map[string]any {
		t.Helper()
		return payload(f.adminRequest("POST", "enterprise/accounts/"+id+":resetPassword", body, status))
	}
	const newValue = `{"new_password":"MyNewPassword123"}`
	reset(newValue, 404)
	cfg.InnerAPI = true
	cfg.InnerAPIKey = "different"
	if reset(newValue, 401)["code"] != "inner_api_unauthorized" {
		t.Fatal("checked setup first")
	}
	cfg.InnerAPIKey = "administrative"
	if reset(newValue, 401)["code"] != "not_setup" {
		t.Fatal("bypassed setup")
	}
	jar := f.setup()
	if reset(`{"new_password":"weak"}`, 404)["message"] != "account not found" {
		t.Fatal("account lookup")
	}
	owner := payload(f.expect("GET", "/identity", "", jar, 200))["account"].(string)
	id = owner
	reset(`{}`, 422)
	reset(`{"new_password":1234}`, 422)
	if reset(`{"new_password":"weak"}`, 400)["message"] != "Password must contain letters and numbers, and the length must be at least 8 characters." {
		t.Fatal("password rules")
	}
	f.expect("POST", "/console/api/login", loginJSON(testPassword), nil, 200)
	key := "isolated:login_error_rate_limit:alice@example.org"
	if err := f.redis.Set(key, "9"); err != nil {
		t.Error(err)
	}
	if reset(newValue, 200)["message"] != "success" || f.redis.Exists(key) {
		t.Fatal("password reset or lockout cleanup failed")
	}
	f.expect("POST", "/console/api/login", loginJSON(testPassword), nil, 401)
	f.expect("POST", "/console/api/login", loginJSON("MyNewPassword123"), nil, 200)
	f.auth.Sessions = resetUnavailable{f.auth.Sessions}
	id = uuid.NewString()
	pgtest.Exec(t, f.db, `INSERT INTO accounts(id,name,email,status) VALUES($1,'Pending','Pending@example.org','pending')`, id)
	reset(newValue, 200)
	pgtest.Exec(t, f.db, `UPDATE accounts SET status='active' WHERE id=$1 AND status='pending' AND password IS NOT NULL AND password_salt IS NOT NULL`, id)
	if _, err := f.auth.Accounts.Profile(t.Context(), id); err != nil {
		t.Fatal("pending account password not stored", err)
	}
	f.adminRequest("POST", "enterprise/accounts/"+owner+":unknown", newValue, 404)
	f.adminRequest("POST", "enterprise/accounts/invalid:resetPassword", newValue, 404)
}
