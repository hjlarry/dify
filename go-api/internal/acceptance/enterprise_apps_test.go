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
	d := isolated(t, db, dslDaemon(t))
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
	path := "apps/" + app + "/workflows/draft"
	secret := "temporary-" + uuid.NewString()
	d.JSON("POST", path, object{"hash": d.JSON("GET", path, nil, 200)["hash"], "graph": json.RawMessage(graphLLM), "features": object{}, "environment_variable_patch": object{"environment_variables": []object{{"id": "x", "name": "KEY", "value_type": "secret", "value": secret}}}}, 200)
	draft := d.JSON("GET", path, nil, 200)["id"].(string)
	dsl := "/" + app + "/dsl"
	d.service("", "GET", base+dsl+"?include_secret=true", nil, 401, map[string]string{"X-Inner-Api-Key": "plugin"})
	previous := detail["published_version"].(map[string]any)["id"].(string)
	for _, query := range []string{"", "?include_secret=1", "?include_secret=true&workflow_id=" + previous} {
		if data := get(dsl+query, 200)["data"].(string); strings.Contains(data, secret) || !strings.Contains(data, "Journey") {
			t.Fatal("unexpected export content", query)
		}
	}
	if data := get(dsl+"?include_secret=TrUe", 200)["data"].(string); !strings.Contains(data, secret) {
		t.Fatal("missing requested secret")
	}
	if get(dsl+"?workflow_id=", 400)["code"] != "invalid_workflow_id" || get(dsl+"?workflow_id="+draft, 400)["code"] != "workflow_version_not_published" {
		t.Fatal("invalid or draft version accepted")
	}
	another, _ := d.publish(graphLLM)
	foreign := get("/"+another, 200)["published_version"].(map[string]any)["id"].(string)
	if get(dsl+"?workflow_id="+foreign, 404)["code"] != "workflow_version_not_found" {
		t.Fatal("exported unrelated workflow")
	}
	importPath := "/inner/api/enterprise/workspaces/" + d.Tenant + "/dsl/import"
	d.service("", "POST", importPath, nil, 401, map[string]string{"X-Inner-Api-Key": "plugin"})
	post := func(tenant string, payload object, status int) object {
		t.Helper()
		b, _ := d.service("", "POST", "/inner/api/enterprise/workspaces/"+tenant+"/dsl/import", payload, status, headers)
		var out object
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	post(d.Tenant, object{"creator_email": "demo@example.test"}, 422)
	payload := object{"creator_email": "Demo@example.test", "yaml_content": "!!bad ["}
	if got := post(d.Tenant, payload, 404); got["message"] != "account 'Demo@example.test' not found or inactive" {
		t.Fatal(got)
	}
	payload["creator_email"] = "demo@example.test"
	if got := post(uuid.NewString(), payload, 403); got["message"] != "Workspace membership not found" {
		t.Fatal(got)
	}
	if got := post(d.Tenant, payload, 400); got["status"] != "failed" {
		t.Fatal(got)
	}
	source := get(dsl, 200)["data"].(string)
	payload["yaml_content"] = strings.Replace(source, "0.7.0", "1.0.0", 1)
	if got := post(d.Tenant, payload, 202); got["status"] != "pending" || got["app_id"] != nil {
		t.Fatal(got)
	}
	payload["yaml_content"], payload["name"], payload["description"], payload["app_id"] = source, "Enterprise import", "Restored", app
	got := post(d.Tenant, payload, 200)
	if got["status"] != "completed" || got["app_id"] == app || got["app_mode"] != "workflow" {
		t.Fatal(got)
	}
	copy := get("/"+got["app_id"].(string), 200)
	if copy["name"] != "Enterprise import" || copy["description"] != "Restored" || copy["created_by"].(map[string]any)["id"] != d.Account || copy["workspace_id"] != d.Tenant {
		t.Fatal(copy)
	}
}
