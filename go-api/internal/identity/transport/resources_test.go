package transport_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/identity/repo"
	"github.com/langgenius/dify/go-api/internal/identity/transport"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestResourceTokenManagement(t *testing.T) {
	f := fixture(t)
	jar := f.setup()
	principal := payload(f.expect("GET", "/identity", "", jar, 200))
	ownerID, ws := principal["account"].(string), principal["tenant"].(string)
	pgtest.Exec(t, f.db, "INSERT INTO tenants(id,name) VALUES ($1,'outside')", other)
	pgtest.Exec(t, f.db, `INSERT INTO apps(id,tenant_id,name,mode,enable_site,enable_api) VALUES
        ($1,$4,'one','chat',true,true),($2,$4,'two','workflow',true,true),($3,$5,'foreign','chat',true,true)`, appA, appB, appC, ws, other)
	pgtest.Exec(t, f.db, `INSERT INTO datasets(id,tenant_id,name,created_by) VALUES($1,$2,'Reference',$3)`, account, ws, ownerID)
	const endpoint = "/console/api/resource-access-tokens"
	auth := transport.ServiceAuth{Store: repo.New(f.db, t.TempDir())}
	service := auth.Handler(true, transport.QueryUser, func(w http.ResponseWriter, r *http.Request) {
		subject, _ := domain.Service(r.Context())
		httpserver.WriteJSON(w, 200, map[string]string{"app": subject.AppID})
	})
	access := func(token, app string, want int) {
		t.Helper()
		r := httptest.NewRequest("GET", "/v1/resource?user=guest", nil)
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("X-Dify-App-ID", app)
		out := httptest.NewRecorder()
		service(out, r)
		if out.Code != want {
			t.Fatalf("app %s, status=%d, want %d, %s", app, out.Code, want, out.Body)
		}
	}
	binding := func(a, b string) string {
		return fmt.Sprintf(`{"name":" Demo 100%% ","resources":[{"type":"app","id":%q},{"type":"app","id":%q},{"type":"knowledge","id":%q}]}`, a, b, account)
	}
	f.expect("POST", endpoint, binding(appA, appC), jar, 404)
	if p := payload(f.expect("GET", endpoint, "", jar, 200)); p["total"] != float64(0) {
		t.Fatal("partial creation")
	}
	created := payload(f.expect("POST", endpoint, binding(appA, appB), jar, 201))
	token := created["token"].(string)
	if !strings.HasPrefix(token, "sk-") || len(created["data"].([]any)) != 3 {
		t.Fatal("missing scoped grant")
	}
	rows := created["data"].([]any)
	id := rows[0].(map[string]any)["token_id"].(string)
	relation := ""
	for _, item := range rows {
		row := item.(map[string]any)
		if row["token"] != token || row["name"] != "Demo 100%" || row["resource_name"] == "" {
			t.Fatal("creation fields")
		}
		if row["resource_id"] == appA {
			relation = row["relation_id"].(string)
		}
	}
	access(token, "", 400)
	access(token, appA, 200)
	access(token, appB, 200)
	access(token, appC, 403)
	list := f.expect("GET", endpoint+"?limit=1&keyword=RefERence", "", jar, 200)
	if strings.Contains(list.Body.String(), token) || payload(list)["total"] != float64(1) || len(payload(list)["data"].([]any)) != 3 {
		t.Fatal("listing exposed secret, lost bindings, or paged by relation")
	}
	if p := payload(f.expect("GET", endpoint+"?page=2&limit=1&keyword=%25", "", jar, 200)); p["total"] != float64(1) || len(p["data"].([]any)) != 0 {
		t.Fatal("wrong total for empty page")
	}
	patchURL := endpoint + "/" + id
	f.expect("PATCH", patchURL, binding(appA, appC), jar, 404)
	access(token, appB, 200)
	pgtest.Exec(t, f.db, "UPDATE datasets SET enable_api=false WHERE id=$1", account)
	f.expect("PATCH", patchURL, binding(appA, appA), jar, 403)
	pgtest.Exec(t, f.db, "UPDATE datasets SET enable_api=true WHERE id=$1", account)
	updated := f.expect("PATCH", patchURL, binding(appA, appA), jar, 200)
	if strings.Contains(updated.Body.String(), token) || !strings.Contains(updated.Body.String(), relation) || len(payload(updated)["data"].([]any)) != 2 {
		t.Fatal("retained grant changed or leaked its secret")
	}
	access(token, appB, 403)
	access(token, "", 200)
	pgtest.Exec(t, f.db, "UPDATE tenant_account_joins SET role='admin' WHERE account_id=$1", ownerID)
	f.auth.Config.RBACEnabled = true
	f.expect("GET", endpoint, "", jar, 403)
	f.expect("PATCH", patchURL, binding(appA, appB), jar, 403)
	pgtest.Exec(t, f.db, "UPDATE tenant_account_joins SET role='owner' WHERE account_id=$1", ownerID)
	revoke := patchURL + "/relations/"
	f.expect("DELETE", revoke+other, "", jar, 404)
	access(token, appA, 200)
	f.expect("DELETE", revoke+relation, "", jar, 204)
	access(token, appA, 401)
	var count int
	if err := f.db.QueryRow(t.Context(), "SELECT count(*) FROM resource_access_tokens_relation WHERE token_id=$1", id).Scan(&count); err != nil || count != 0 {
		t.Fatalf("orphan grants %d %v", count, err)
	}
}
