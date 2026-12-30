package acceptance_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestEnterpriseAppsJourney(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.env = append(d.env, "INNER_API=true", "INNER_API_KEY=admin", "INNER_API_KEY_FOR_PLUGIN=plugin",
		"APP_WEB_URL=https://web.example/sites/", "SERVICE_API_URL=https://svc.example/api/v1/")
	d.start("api")
	d.Login()
	app, _ := d.publish(graphLLM)
	const base = "/inner/api/enterprise/apps"
	headers := map[string]string{"X-Inner-Api-Key": "admin"}
	get := func(path string, status int) object {
		t.Helper()
		b, _ := d.service("", "GET", base+path, nil, status, headers)
		var out object
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	d.service("", "GET", base, nil, 401, map[string]string{"X-Inner-Api-Key": "plugin"})
	for _, invalid := range []string{"page=", "page=100000", "limit=101", "name=" + strings.Repeat("x", 256), "workspace_ids=", "workspace_ids=" + d.Tenant + "&workspace_ids=bad", "modes=workflow&modes=abc", "sort_by=updated_at", "sort_order=ASC"} {
		if v := get("?"+invalid, 400); v["code"] != "bad_request" {
			t.Fatal(v)
		}
	}
	list := get("?workspace_ids="+uuid.NewString()+"&workspace_ids="+d.Tenant+"&modes=agent&modes=workflow&name=+JOUR+&sort_by=name&sort_order=asc&limit=2&limit=0", 200)
	if list["total"] != float64(1) || list["limit"] != float64(2) || list["has_more"] != false {
		t.Fatal(list)
	}
	row := list["data"].([]any)[0].(map[string]any)
	if row["id"] != app || row["published"] != true || row["created_by"].(map[string]any)["id"] != d.Account {
		t.Fatal(row)
	}
	detail := get("/"+app, 200)
	if detail["published_version_count"] != float64(1) || detail["last_invoked_at"] != nil || detail["failed_invocation_count_24h"] != float64(0) || detail["site"].(map[string]any)["app_base_url"] != "https://web.example/sites" {
		t.Fatal(detail)
	}
	api := detail["api"].(map[string]any)
	if api["api_key_count"] != float64(1) || api["base_url"] != "https://svc.example/api/v1" {
		t.Fatal(api)
	}
	if result := get("/"+uuid.NewString(), 404); len(result) != 1 || result["message"] != "app not found" {
		t.Fatal(result)
	}
}
