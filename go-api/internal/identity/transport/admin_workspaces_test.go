package transport_test

import (
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"net/http/httptest"
	"testing"
)

func TestAdminWorkspaces(t *testing.T) {
	f := fixture(t)
	const path = "/console/api/all-workspaces"
	get := func(query, key string, jar cookies, status int) map[string]any {
		t.Helper()
		req := httptest.NewRequest("GET", path+query, nil)
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		for k, v := range jar {
			req.Header.Add("Cookie", k+"="+v)
		}
		w := httptest.NewRecorder()
		f.mux.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatal(w.Code, w.Body.String())
		}
		return payload(w)
	}
	get("", "", nil, 401)
	jar := f.setup()
	get("", "admin", nil, 401)
	f.auth.Config.AdminAPIKey = "admin"
	get("", "", nil, 401)
	get("?page=0", "wrong", nil, 401)
	get("", "admin", jar, 401)
	get("", "", jar, 401)
	get("?page=0", "admin", nil, 422)
	get("?page=100000", "admin", nil, 422)
	get("?limit=101", "admin", nil, 422)
	pgtest.Exec(t, f.db, `insert into tenants(name,status,created_at,custom_config)values('later','normal',now()+interval '1 day','private'),('latest','archive',now()+interval '2 days','secret')`)
	d := get("?limit=2", "admin", nil, 200)
	items := d["data"].([]any)
	if len(items) != 2 || d["has_more"] != true || d["total"] != float64(3) || d["page"] != float64(1) {
		t.Fatal(d)
	}
	item := items[0].(map[string]any)
	if len(item) != 4 || item["name"] != "latest" || item["status"] != "archive" || item["created_at"] == nil || item["id"] == nil {
		t.Fatal(d)
	}
	d = get("?limit=2&page=2", "admin", nil, 200)
	if len(d["data"].([]any)) != 1 || d["has_more"] != false {
		t.Fatal(d)
	}
	d = get("?page=99999", "admin", nil, 200)
	if len(d["data"].([]any)) != 0 || d["has_more"] != false || d["total"] != float64(3) {
		t.Fatal(d)
	}
}
