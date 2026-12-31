package acceptance_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestOpenDeleteApp(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	stop := d.start("api")
	d.Login()
	app, _ := d.publish(graphLLM)
	deployed, _ := d.publish(graphLLM)
	token := d.settingsToken()
	_, resource := d.personal(app)
	read := d.openGrant("openapi:read", d.Tenant)
	write := d.openGrant("openapi:write", d.Tenant)
	path := openPrefix + "/apps/" + app
	for _, key := range []string{read, resource} {
		d.json(key, "DELETE", path, nil, 403)
	}
	pgtest.Exec(t, db, "UPDATE tenant_account_joins SET role='normal' WHERE account_id=$1 AND tenant_id=$2", d.Account, d.Tenant)
	d.json(token, "DELETE", path, nil, 403)
	pgtest.Exec(t, db, "UPDATE tenant_account_joins SET role='owner' WHERE account_id=$1 AND tenant_id=$2", d.Account, d.Tenant)
	pgtest.Exec(t, db, "UPDATE apps SET enable_api=false WHERE id=$1", app)
	if out := d.json(write, "DELETE", path, nil, 200); out["result"] != "success" {
		t.Fatal(out)
	}
	d.json(token, "DELETE", path, nil, 404)
	stop()
	// Access must remain intact if the external deployment guard cannot give
	// an affirmative answer, including while the guard itself is unavailable.
	var status atomic.Int32
	enterprise := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Enterprise-Api-Secret-Key") != "app-delete" {
			t.Error("enterprise secret missing")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/inner/api/info":
			_ = json.NewEncoder(w).Encode(object{"License": object{"status": "active"}})
		case "/inner/api/app-deploy/lifecycle/app-deletable":
			var body object
			if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&body) != nil || body["appId"] != deployed {
				t.Error("wrong target", body)
				http.Error(w, "wrong app", 400)
				return
			}
			if status.Load() == 503 {
				http.Error(w, "offline", http.StatusServiceUnavailable)
				return
			}
			_ = json.NewEncoder(w).Encode(object{"deletable": status.Load() == 200})
		default:
			t.Error("unexpected enterprise call", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(enterprise.Close)
	d.env = append(d.env, "DEPLOYMENT_EDITION=ENTERPRISE", "ENTERPRISE_API_URL="+enterprise.URL, "ENTERPRISE_API_SECRET_KEY=app-delete")
	d.start("api")
	path = openPrefix + "/apps/" + deployed
	if out := d.json(token, "DELETE", path, nil, 409); out["code"] != "app_in_use" || out["hint"] != "Undeploy it from every environment before deleting the app." {
		t.Fatal(out)
	}
	status.Store(503)
	if out := d.json(token, "DELETE", path, nil, 503); out["code"] != "app_deploy_unavailable" {
		t.Fatal(out)
	}
	status.Store(200)
	if out := d.json(token, "DELETE", path, nil, 200); out["result"] != "success" {
		t.Fatal(out)
	}
	var jobs int
	if err := db.QueryRow(t.Context(), "SELECT count(*) FROM go_app_deletions WHERE tenant_id=$1 AND app_id IN ($2,$3)", d.Tenant, app, deployed).Scan(&jobs); err != nil || jobs != 2 {
		t.Fatal(jobs, err)
	}
}
