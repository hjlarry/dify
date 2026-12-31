package acceptance_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

func TestEnterprisePublishPolicy(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	stop := d.start("api")
	d.Login()
	d.openModel()
	app, key := d.publish(graphLLM)
	token := d.settingsToken()
	stop()
	var mode atomic.Int32
	var checks atomic.Int32
	ee := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/inner/api/info":
			_ = json.NewEncoder(w).Encode(object{"License": object{"status": "active"}})
		case "/v1/plugin-manager/inner/check-credential-policy-compliance":
			checks.Add(1)
			var b object
			if r.Header.Get("Plugin-Manager-Inner-Api-Secret-Key") != "pm" || json.NewDecoder(r.Body).Decode(&b) != nil || b["provider"] != mock.Provider || b["credential_type"] != float64(0) || b["dify_credential_id"] == "" {
				t.Error("wrong model policy target")
				http.Error(w, "bad", 400)
				return
			}
			if mode.Load() == 1 {
				// Another author saves a draft while the policy service is running.
				ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
				defer cancel()
				n, err := db.Exec(ctx, `UPDATE workflows SET updated_at=clock_timestamp(),features='{"changed":true}' WHERE app_id=$1 AND version='draft'`, app)
				if err != nil || n.RowsAffected() != 1 {
					t.Error("policy check blocked draft changes", err)
				}
			}
			_ = json.NewEncoder(w).Encode(object{"result": mode.Load() != 0})
		default:
			t.Error(r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(ee.Close)
	d.env = append(d.env, "DEPLOYMENT_EDITION=ENTERPRISE", "ENTERPRISE_API_URL="+ee.URL, "ENTERPRISE_API_SECRET_KEY=ee", "ENTERPRISE_PLUGIN_MANAGER_API_URL="+ee.URL, "ENTERPRISE_PLUGIN_MANAGER_API_SECRET_KEY=pm")
	stop = d.start("api")
	path := openPrefix + "/apps/" + app + ":publish"
	d.json(token, "POST", path, object{}, 400)
	mode.Store(1)
	if got := d.json(token, "POST", path, object{}, 409); got["code"] != "draft_workflow_not_sync" {
		t.Fatal(got)
	}
	mode.Store(2)
	d.json(token, "POST", path, object{}, 200)
	var versions int
	err := db.QueryRow(t.Context(), `SELECT count(*) FROM workflows WHERE app_id=$1 AND version<>'draft'`, app).Scan(&versions)
	if err != nil || versions != 2 || checks.Load() != 3 {
		t.Fatal("unexpected policy checks or releases", versions, checks.Load(), err)
	}
	stop()
	d.env = append(d.env, "ENTERPRISE_DISABLE_RUNTIME_CREDENTIAL_CHECK=true")
	d.start("api")
	mode.Store(0)
	d.runApp(key)
	if checks.Load() != 3 {
		t.Fatal("unexpected runtime check", checks.Load())
	}
	d.json(token, "POST", path, object{}, 400)
	if checks.Load() != 4 {
		t.Fatal("release policy was skipped", checks.Load())
	}
}
