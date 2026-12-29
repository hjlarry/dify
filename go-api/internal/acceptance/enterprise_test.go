package acceptance_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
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
			json.NewEncoder(w).Encode(object{"License": object{"status": status}, "EnableEmailPasswordLogin": true, "Branding": object{"applicationTitle": "Edition test"}})
		case "/inner/api/workspace/" + d.Tenant + "/info":
			json.NewEncoder(w).Encode(object{"WorkspaceMembers": object{"enabled": true, "used": 1, "limit": 15}})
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
			http.Error(w, "offline", 503)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(object{"allowed": allowed.Load()})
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
