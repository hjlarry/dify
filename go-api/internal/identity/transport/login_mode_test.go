package transport_test

import (
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestConsoleAccountLoginModes(t *testing.T) {
	f := mailFixture(t)
	registered := f.cloudRegistration()
	const login = "/console/api/login"
	const refresh = "/console/api/refresh-token"
	const endUser = `{"mode":"end_user"}`
	body := strings.Replace(loginJSON("Fresh5678"), "Alice@example.org", "cloud@example.org", 1)
	accountOnly := strings.TrimSuffix(body, "}") + `,"mode":"end_user"}`
	f.expect("POST", login, accountOnly, nil, 403)
	f.expect("POST", refresh, endUser, registered, 403)
	f.auth.Config.WebappAccountLogin = true
	f.expect("POST", login, strings.TrimSuffix(accountOnly, "}")+`,"invite_token":"link"}`, nil, 400)
	f.expect("POST", refresh, `{"mode":"unknown"}`, registered, 422)
	f.expect("POST", refresh, "{}", registered, 401)
	jar := collect(f.expect("POST", refresh, endUser, registered, 200))
	f.expect("POST", refresh, endUser, registered, 401)
	f.expect("GET", "/identity", "", jar, 401)
	f.auth.Config.AllowCreateWorkspace = true
	account := collect(f.expect("POST", login, accountOnly, nil, 200))
	f.expect("GET", "/identity", "", account, 401)
	var ok bool
	if err := f.db.QueryRow(t.Context(), `select status='uninitialized' and initialized_at is null and not exists(select 1 from tenants) from accounts`).Scan(&ok); err != nil || !ok {
		t.Fatal(ok, err)
	}
	active := collect(f.expect("POST", login, body, nil, 200))
	if p := payload(f.expect("GET", "/console/api/account/profile", "", active, 200)); p["has_owned_tenant"] != true || p["first_workspace_created_at"] == nil {
		t.Fatal(p)
	}
	f.expect("POST", refresh, "", active, 200)
	pgtest.Exec(t, f.db, "update accounts set status='banned'")
	f.expect("POST", refresh, endUser, account, 401)
}

func TestConsolePasswordMissingWorkspace(t *testing.T) {
	f := fixture(t)
	f.setup()
	pgtest.Exec(t, f.db, "delete from tenant_account_joins")
	f.auth.Config.AllowCreateWorkspace = true
	w := f.expect("POST", "/console/api/login", loginJSON(testPassword), nil, 200)
	if d := payload(w); d["result"] != "fail" || len(collect(w)) != 0 {
		t.Fatal(d)
	}
	f.auth.Config.WebappAccountLogin = true
	body := strings.TrimSuffix(loginJSON(testPassword), "}") + `,"mode":"end_user"}`
	if jar := collect(f.expect("POST", "/console/api/login", body, nil, 200)); len(jar) != 3 {
		t.Fatal("missing account-only session")
	}
}
