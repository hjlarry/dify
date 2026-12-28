package transport_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/identity/repo"
	"github.com/langgenius/dify/go-api/internal/identity/transport"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

const (
	tenant  = "10000000-0000-4000-8000-000000000001"
	other   = "10000000-0000-4000-8000-000000000002"
	account = "20000000-0000-4000-8000-000000000001"
	appA    = "30000000-0000-4000-8000-000000000001"
	appB    = "30000000-0000-4000-8000-000000000002"
	appC    = "30000000-0000-4000-8000-000000000003"
)

func TestServiceTokenOwnership(t *testing.T) {
	db := pgtest.Open(t)
	exec := func(query string, args ...any) { t.Helper(); pgtest.Exec(t, db, query, args...) }
	exec("INSERT INTO tenants(id,name) VALUES($1,'first'),($2,'other')", tenant, other)
	exec("INSERT INTO accounts(id,name,email) VALUES($1,'owner','owner@example.org')", account)
	exec("INSERT INTO tenant_account_joins(tenant_id,account_id,role) VALUES($1,$2,'owner')", tenant, account)
	exec(`INSERT INTO apps(id,tenant_id,name,mode,enable_site,enable_api) VALUES
        ($1,$4,'A','chat',true,true),($2,$4,'B','workflow',true,true),($3,$5,'C','chat',true,true)`, appA, appB, appC, tenant, other)
	exec(`INSERT INTO api_tokens(app_id,tenant_id,token,type) VALUES
        ($1,NULL,'app-legacy','app'),($1,$2,'app-mismatch','app'),($1,$3,'app-live','app'),($1,$3,'dataset-only','dataset'),($4,$2,'app-other','app')`, appA, other, tenant, appC)
	exec(`INSERT INTO resource_access_tokens(id,tenant_id,name,track_id,token,created_by) VALUES
        (gen_random_uuid(),$1,'both','1','sk-both',$2),(gen_random_uuid(),$1,'one','2','sk-one',$2),(gen_random_uuid(),$1,'wrong','3','sk-wrong',$2)`, tenant, account)
	exec(`INSERT INTO resource_access_tokens_relation(id,token_id,resource_type,app_id)
        SELECT gen_random_uuid(),k.id,'app',a.id FROM resource_access_tokens k CROSS JOIN apps a
        WHERE (k.name='both' AND a.name IN ('A','B')) OR (k.name='one' AND a.name='A') OR (k.name='wrong' AND a.name='C')`)
	auth := transport.ServiceAuth{Store: repo.New(db, t.TempDir())}
	serve := func(w http.ResponseWriter, r *http.Request) {
		subject, ok := domain.Service(r.Context())
		if !ok {
			t.Error("missing service subject")
		}
		httpserver.WriteJSON(w, 200, subject)
	}
	request := func(key, app, user string, input transport.UserInput, status int) domain.ServiceSubject {
		t.Helper()
		r := httptest.NewRequest("POST", "/v1/test?user="+user, nil)
		r.Header.Set("Authorization", key)
		r.Header.Set("X-Dify-App-ID", app)
		w := httptest.NewRecorder()
		auth.Handler(true, input, serve)(w, r)
		if w.Code != status || w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("expected %d: %d %s", status, w.Code, w.Body)
		}
		if status == 401 && w.Header().Get("WWW-Authenticate") != `Bearer realm="api"` {
			t.Error("missing challenge")
		}
		var sub domain.ServiceSubject
		if status == 200 {
			if err := json.Unmarshal(w.Body.Bytes(), &sub); err != nil {
				t.Error(err)
			}
		}
		return sub
	}
	user := transport.QueryUser
	for _, key := range []string{"", "Bearer", "Bearer  ", "Bearer app-live extra", "Bearer\u00a0app-live", "Basic app-live", "Bearer dataset-only", "Bearer unknown", "Bearer sk-missing"} {
		request(key, "", "x", func(*http.Request) (string, error) { t.Error("read input before auth"); return "", nil }, 401)
	}
	request("Bearer app-mismatch", "", "x", user, 403)
	request("Bearer sk-wrong", appC, "x", user, 403)
	request("Bearer sk-both", "", "x", user, 400)
	request("Bearer sk-one", appC, "x", user, 403)
	request("Bearer app-live", "", "", user, 400)
	request("Bearer app-live", "", "x", func(*http.Request) (string, error) { return "", domain.Reject(422, "invalid", "bad payload") }, 422)
	owner := request("Bearer app-live", "", "", nil, 200)
	if owner.OwnerID != account || owner.EndUserID != "" || owner.TenantID != tenant {
		t.Fatalf("owner %+v", owner)
	}
	countUsers := func() int {
		var n int
		if err := db.QueryRow(t.Context(), "SELECT count(*) FROM end_users").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := countUsers(); n != 0 {
		t.Fatalf("created %d users before validation", n)
	}
	var wg sync.WaitGroup
	ids := make([]string, 16)
	for i := range ids {
		wg.Go(func() { ids[i] = request("bEaReR\tapp-legacy", appC, "x", user, 200).EndUserID })
	}
	wg.Wait()
	if n := countUsers(); n != 1 {
		t.Fatalf("concurrent first calls made %d users", n)
	}
	for _, id := range ids {
		if id == "" || id != ids[0] {
			t.Fatalf("inconsistent identity %v", ids)
		}
	}
	a := request("Bearer sk-one", "", "x", user, 200)
	if !a.ResourceToken || a.Mode != "chat" || a.EndUserID != ids[0] || a.TenantID != tenant || a.AppID != appA || a.SessionID != "x" {
		t.Fatalf("legacy binding %+v", a)
	}
	b := request("Bearer sk-both", appB, "x", user, 200)
	c := request("Bearer app-other", "", "x", user, 200)
	if b.EndUserID == a.EndUserID || b.AppID != appB || c.TenantID != other || c.EndUserID == b.EndUserID || c.EndUserID == a.EndUserID {
		t.Fatal("cross-app or cross-workspace end user")
	}
	exec(`INSERT INTO end_users(tenant_id,app_id,type,session_id,account_id) VALUES
        ($1,$2,'service_api','legacy',NULL),($1,$2,'app-deploy','special',NULL),($1,$2,'browser','special',$3)`, tenant, appA, account)
	legacy := request("Bearer app-legacy", "", "legacy", user, 200)
	request("Bearer app-legacy", "", "special", user, 200)
	var typ string
	if err := db.QueryRow(t.Context(), "SELECT type FROM end_users WHERE id=$1", legacy.EndUserID).Scan(&typ); err != nil || typ != "service-api" || countUsers() != 7 {
		t.Fatal("legacy conversion or protected identity failed", err, typ)
	}
	exec("UPDATE apps SET enable_api=false WHERE id=$1", appA)
	request("Bearer app-live", "", "disabled", user, 403)
	exec("UPDATE apps SET enable_api=true WHERE id=$1", appA)
	exec("UPDATE tenants SET status='archive' WHERE id=$1", tenant)
	request("Bearer sk-one", "", "archived", user, 403)
	exec("UPDATE tenants SET status='normal' WHERE id=$1", tenant)
	request("Bearer app-live", "", "x", func(*http.Request) (string, error) {
		exec("DELETE FROM api_tokens WHERE token='app-live'")
		return "revoked", nil
	}, 401)
	request("Bearer sk-one", "", "x", func(*http.Request) (string, error) {
		exec("DELETE FROM resource_access_tokens_relation WHERE token_id IN (SELECT id FROM resource_access_tokens WHERE token='sk-one')")
		return "revoked", nil
	}, 403)
	exec(`INSERT INTO workflows(tenant_id,app_id,type,version,graph,features,created_by,updated_at)
        VALUES ($1,$2,'workflow','one','{"nodes":[{"data":{"type":"tool","credential_source":"end_user"}}]}','{}',$3,now())`, tenant, appB, account)
	request("Bearer sk-both", appB, "x", func(*http.Request) (string, error) {
		exec("UPDATE apps SET workflow_id=(SELECT id FROM workflows WHERE app_id=$1) WHERE id=$1", appB)
		return "republished", nil
	}, 403)
	request("Bearer sk-both", appB, "x", func(*http.Request) (string, error) { t.Error("input read for personal-auth app"); return "x", nil }, 403)
	exec("UPDATE workflows SET graph='broken' WHERE app_id=$1", appB)
	request("Bearer sk-both", appB, "y", user, 400)
	if countUsers() != 7 {
		t.Fatal("rejected requests provisioned users")
	}
	exec(`UPDATE workflows SET graph='{"nodes":[{"type":"custom-note","data":{"type":"tool","credential_source":"end_user"}}]}' WHERE app_id=$1`, appB)
	if strings.TrimSpace(request("Bearer sk-both", appB, "x", user, 200).WorkflowID) == "" {
		t.Fatal("missing authorized publication")
	}
}
