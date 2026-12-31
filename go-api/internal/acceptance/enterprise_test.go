package acceptance_test

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

// This is an HTTP contract test against the Enterprise and RBAC ports. The
// fixture has no permission to read or change the Go deployment's database.
func TestEnterpriseDeployment(t *testing.T) {
	pg := pgtest.Open(t)
	d := isolated(t, pg, modelDaemon(t))
	stop := d.start("api")
	d.Login()
	app, key := d.publish(graphLLM)
	stop()
	var expired, allowed, offline atomic.Bool
	enterprise := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Enterprise-Api-Secret-Key") != "test-enterprise" || r.Method != "GET" {
			t.Error("enterprise request headers or method")
			http.Error(w, "invalid", 400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/inner/api/info":
			status := "active"
			if expired.Load() {
				status = "expired"
			}
			_ = json.NewEncoder(w).Encode(object{"License": object{"status": status}, "EnableEmailPasswordLogin": true, "Branding": object{"applicationTitle": "Edition test"}})
		case "/inner/api/workspace/" + d.Tenant + "/info":
			_ = json.NewEncoder(w).Encode(object{"WorkspaceMembers": object{"enabled": true, "used": 1, "limit": 15}})
		default:
			t.Error("unexpected enterprise call", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(enterprise.Close)
	rbac := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		if r.Method != "POST" || r.URL.Path != "/inner/api/rbac/check-access" || r.Header.Get("Enterprise-Api-Secret-Key") != "test-enterprise" ||
			r.Header.Get("X-Inner-Tenant-Id") != d.Tenant || r.Header.Get("X-Inner-Account-Id") != d.Account ||
			json.NewDecoder(r.Body).Decode(&body) != nil || body["tenant_id"] != d.Tenant || body["account_id"] != d.Account ||
			body["resource_type"] != "app" || body["resource_id"] != app || body["scene"] != "app_release_and_version" {
			t.Error("wrong RBAC scope", r.URL.Path, body)
			http.Error(w, "invalid", 400)
			return
		}
		if offline.Load() {
			http.Error(w, "offline", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(object{"allowed": allowed.Load()})
	}))
	t.Cleanup(rbac.Close)
	d.env = append(d.env, "DEPLOYMENT_EDITION=ENTERPRISE", "ENTERPRISE_API_URL="+enterprise.URL,
		"ENTERPRISE_API_SECRET_KEY=test-enterprise", "RBAC_ENABLED=true", "ENTERPRISE_RBAC_API_URL="+rbac.URL)
	d.start("api")
	sys := d.JSON("GET", "system-features", nil, 200)
	if sys["deployment_edition"] != "ENTERPRISE" || sys["rbac_enabled"] != true || sys["branding"].(object)["application_title"] != "Edition test" || sys["license"].(object)["status"] != "active" {
		t.Fatal("wrong enterprise flags", sys)
	}
	d.JSON("GET", "account/profile", nil, 401)
	d.SignIn()
	if d.JSON("GET", "features", nil, 200)["workspace_members"].(object)["limit"] != float64(15) {
		t.Fatal("workspace limit")
	}
	path := "apps/" + app + "/api-keys"
	// The app maintainer has access without a remote grant. Workspace
	// ownership alone still requires an RBAC decision.
	d.JSON("GET", path, nil, 200)
	pgtest.Exec(t, pg, "UPDATE apps SET maintainer=NULL WHERE id=$1 AND tenant_id=$2", app, d.Tenant)
	d.JSON("GET", path, nil, 403)
	d.JSON("POST", path, object{}, 403)
	allowed.Store(true)
	offline.Store(true)
	d.JSON("POST", path, object{}, 503)
	offline.Store(false)
	keys := d.JSON("GET", path, nil, 200)["data"].([]any)
	if len(keys) != 1 || keys[0].(object)["token"] != key {
		t.Fatal("denied or unavailable authorization changed application keys")
	}
	expired.Store(true)
	if d.JSON("GET", "account/profile", nil, 401)["code"] != "unauthorized_and_force_logout" {
		t.Fatal("expired license did not request logout")
	}
	expired.Store(false)
	d.JSON("GET", path, nil, 401)
}

// A fresh app must not accept requests between the local commit and the
// Enterprise write. Inspect the committed row from a separate connection.
func TestEnterpriseAppInitialization(t *testing.T) {
	pg := pgtest.Open(t)
	daemon := mock.New(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		if c.Path != "management/installation/fetch/batch" {
			t.Error("unexpected app dependency lookup", c.Path)
		}
		mock.Reply(w, []object{})
	})
	d := isolated(t, pg, daemon)
	stop := d.start("api")
	d.Login()
	src := d.JSON("POST", "apps", object{"mode": "chat", "name": "Source"}, 201)["id"].(string)
	pgtest.Exec(t, pg, `UPDATE app_model_configs SET pre_prompt='Reply' WHERE app_id=$1`, src)
	d.JSON("POST", "apps/"+src+"/site-enable", object{"enable_site": false}, 200)
	stop()
	var policy atomic.Value
	policy.Store("private_all")
	var fail atomic.Bool
	writes := make(chan object, 12)
	var reads atomic.Int32
	ee := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Enterprise-Api-Secret-Key") != "test-initial" {
			t.Error("missing enterprise secret")
		}
		w.Header().Set("Content-Type", "application/json")
		reply := json.NewEncoder(w)
		switch r.Method + " " + r.URL.Path {
		case "GET /inner/api/info":
			_ = reply.Encode(object{"License": object{"status": "active"}, "EnableEmailPasswordLogin": true})
		case "GET /inner/api/workspace/" + d.Tenant + "/info":
			_ = reply.Encode(object{})
		case "GET /inner/api/webapp/access-mode/id":
			if r.URL.Query().Get("appId") != src {
				t.Errorf("wrong source %v", r.URL.Query())
			}
			reads.Add(1)
			if policy.Load() == "unavailable" {
				w.WriteHeader(503)
				return
			}
			_ = reply.Encode(object{"accessMode": policy.Load()})
		case "POST /inner/api/webapp/access-mode":
			var body object
			if json.NewDecoder(r.Body).Decode(&body) != nil || len(body) != 2 || body["appId"] == src {
				t.Error("invalid initial access", body)
				w.WriteHeader(400)
				return
			}
			var ready bool
			err := pg.QueryRow(r.Context(), `SELECT enable_api OR enable_site FROM apps WHERE id=$1 AND tenant_id=$2`, body["appId"], d.Tenant).Scan(&ready)
			if err != nil || ready {
				t.Errorf("new app was missing or live before policy commit: %v %v", ready, err)
			}
			writes <- body
			if fail.Load() {
				w.WriteHeader(503)
				return
			}
			_ = reply.Encode(object{"message": "ok"})
		default:
			t.Error("unexpected enterprise call", r.Method, r.URL.Path)
			w.WriteHeader(400)
		}
	}))
	t.Cleanup(ee.Close)
	d.env = append(d.env, "DEPLOYMENT_EDITION=ENTERPRISE", "WEBAPP_PUBLIC_ACCESS_ENABLED=false", "ENTERPRISE_API_URL="+ee.URL, "ENTERPRISE_API_SECRET_KEY=test-initial")
	d.start("api")
	d.SignIn()
	check := func(id any, mode string, wantSite, wantAPI bool) {
		t.Helper()
		select {
		case body := <-writes:
			if body["accessMode"] != mode || id != nil && body["appId"] != id {
				t.Fatal(id, body)
			}
			var site, api bool
			err := pg.QueryRow(t.Context(), `SELECT enable_site,enable_api FROM apps WHERE id=$1 AND tenant_id=$2`, body["appId"], d.Tenant).Scan(&site, &api)
			if err != nil || site != wantSite || api != wantAPI {
				t.Fatal("invalid app flags", site, api, err)
			}
		default:
			t.Fatal("missing enterprise write")
		}
	}
	fresh := d.JSON("POST", "apps", object{"name": "New", "mode": "workflow"}, 201)
	check(fresh["id"], "private", true, true)
	imported := d.JSON("POST", "apps/imports", object{"mode": "yaml-content", "yaml_content": "version: 0.7.0\nkind: app\napp: {mode: chat, name: Imported}\nmodel_config:\n  model: {provider: demo, name: chat, mode: chat, completion_params: {}}\n"}, 200)
	check(imported["app_id"], "private", true, true)
	for _, test := range []struct{ source, want string }{{"private_all", "private_all"}, {"public", "private"}, {"unavailable", "private"}, {"sso_verified", "sso_verified"}} {
		policy.Store(test.source)
		clone := d.JSON("POST", "apps/"+src+"/copy", object{"name": "Clone"}, 201)
		check(clone["id"], test.want, true, true)
	}
	converted := d.JSON("POST", "apps/"+src+"/convert-to-workflow", object{}, 200)
	check(converted["new_app_id"], "sso_verified", false, true)
	fail.Store(true)
	d.JSON("POST", "apps", object{"name": "Offline", "mode": "chat"}, 503)
	check(nil, "private", false, false)
	d.JSON("POST", "apps/"+src+"/convert-to-workflow", object{}, 503)
	check(nil, "sso_verified", false, false)
	if reads.Load() != 6 || len(writes) != 0 {
		t.Fatal("unexpected policy calls", reads.Load(), len(writes))
	}
}

// A member can lose the last workspace between two sign-ins. Console
// admission must not leave behind an initialized account or issue a session.
func TestEnterpriseLoginAfterLastWorkspaceRemoval(t *testing.T) {
	pg := pgtest.Open(t)
	d := isolated(t, pg, modelDaemon(t))
	stop := d.start("api")
	const email = "former@example.test"
	const password = "Pass123456!"
	d.JSON("POST", "setup", object{"name": "Former", "email": email, "password": password, "language": "en-US"}, 201)
	stop()
	pgtest.Exec(t, pg, "DELETE FROM tenant_account_joins WHERE account_id IN (SELECT id FROM accounts WHERE email=$1)", email)
	pgtest.Exec(t, pg, "UPDATE accounts SET status='uninitialized',last_login_at=NULL,initialized_at=NULL WHERE email=$1", email)
	var allow atomic.Bool
	var used atomic.Int32
	used.Store(1)
	ee := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/inner/api/info" || r.Method != "GET" || r.Header.Get("Enterprise-Api-Secret-Key") != "local" {
			t.Error("unexpected enterprise request", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(object{"EnableEmailPasswordLogin": true, "IsAllowCreateWorkspace": allow.Load(), "License": object{"status": "active", "workspaces": object{"enabled": true, "limit": 1, "used": used.Load()}}})
	}))
	t.Cleanup(ee.Close)
	d.env = append(d.env, "DEPLOYMENT_EDITION=ENTERPRISE", "ENTERPRISE_API_URL="+ee.URL, "ENTERPRISE_API_SECRET_KEY=local", "WEBAPP_ACCOUNT_PASSPORT_ENABLED=true")
	d.start("api")
	login := object{"email": email, "password": base64.StdEncoding.EncodeToString([]byte(password))}
	for _, tc := range []struct {
		allow bool
		used  int32
		want  int
	}{{false, 1, 200}, {true, 1, 400}, {true, 0, 200}} {
		allow.Store(tc.allow)
		used.Store(tc.used)
		got := d.JSON("POST", "login", login, tc.want)
		if tc.want == 400 {
			if got["code"] != "limit_exceeded" {
				t.Fatal(got)
			}
		} else if got["result"] != "fail" || got["data"] != "workspace not found, please contact system admin to invite you to join in a workspace" {
			t.Fatal(got)
		}
		d.JSON("GET", "account/profile", nil, 401)
	}
	check := func(login bool) {
		t.Helper()
		var intact bool
		err := pg.QueryRow(t.Context(), `SELECT status='uninitialized' AND initialized_at IS NULL AND (last_login_at IS NOT NULL)=$2
		  AND NOT EXISTS(SELECT 1 FROM tenant_account_joins j WHERE j.account_id=a.id)
		  FROM accounts a WHERE email=$1`, email, login).Scan(&intact)
		if err != nil || !intact {
			t.Fatal("account or membership changed", login, err)
		}
	}
	check(false)
	login["mode"] = "end_user"
	if got := d.JSON("POST", "login", login, 200); got["result"] != "success" {
		t.Fatal(got)
	}
	check(true)
}
