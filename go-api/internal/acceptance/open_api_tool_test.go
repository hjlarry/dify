package acceptance_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestOpenAPIToolManagement(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.start("api")
	d.Login()
	token := d.settingsToken()
	read := d.openGrant("openapi:read", d.Tenant)
	url := openPrefix + "/workspaces/" + d.Tenant + "/api-tool-providers"
	const schema = `{"openapi":"3.0.0","info":{"description":"Books"},"servers":[{"url":"https://api.example.net"}],"paths":{"/books":{"get":{"operationId":"books"}}}}`
	const secret = "private-query-value"
	payload := object{"name": "library", "icon": object{"background": "#000", "content": "B"}, "credentials": object{"auth_type": "api_key_query", "api_key_value": secret},
		"schema_type": "openapi", "schema": schema, "custom_disclaimer": "notice", "labels": []string{"tools"}}
	// Exercise the API binary wiring with a local fixture that the outbound
	// destination policy must decline without contacting the API itself.
	local := strings.Replace(schema, "https://api.example.net", d.URL, 1)
	preview := d.JSON("POST", "workspaces/current/tool-provider/api/test/pre", object{"schema_type": "openapi", "schema": local, "tool_name": "books", "credentials": object{"auth_type": "none"}, "parameters": object{}}, 200)
	if preview["error"] == nil {
		t.Fatal("unexpected local request")
	}
	d.json(read, "POST", url, payload, 403)
	payload["unexpected"] = true
	d.json(token, "POST", url, payload, 422)
	delete(payload, "unexpected")
	res := d.json(token, "POST", url, payload, 201)
	if len(res) != 10 || res["tools"].([]any)[0] != "books" || res["name"] != "library" || res["credentials"].(object)["api_key_value"] == secret || res["custom_disclaimer"] != "notice" {
		t.Fatal("incorrect OpenAPI detail")
	}
	d.json(token, "POST", url, payload, 400)
	got := d.json(read, "GET", url+"/library", nil, 200)
	if got["schema"] != schema || got["labels"].([]any)[0] != "tools" || got["description"] != "Books" {
		t.Fatal("missing schema details")
	}
	payload["name"] = "other"
	d.json(token, "POST", url, payload, 201)
	d.json(read, "GET", url+"?bad=1", nil, 422)
	page := d.json(read, "GET", url+"?limit=1", nil, 200)
	row := page["data"].([]any)[0].(object)
	data, _ := json.Marshal(page)
	if len(row) != 5 || page["total"] != float64(2) || page["has_more"] != true || len(page["hints"].([]any)) != 1 || strings.Contains(string(data), secret) || strings.Contains(string(data), "api.example.net") {
		t.Fatal("unexpected data in API list")
	}
	d.json(token, "PUT", url+"/library", payload, 400)
	payload["name"] = "books"
	payload["credentials"] = res["credentials"]
	if updated := d.json(token, "PUT", url+"/library", payload, 200); updated["name"] != "books" || updated["credentials"].(object)["api_key_value"] != res["credentials"].(object)["api_key_value"] {
		t.Fatal("update lost credentials")
	}
	if missing := d.json(token, "GET", url+"/library", nil, 404); missing["code"] != "provider_not_found" {
		t.Fatal(missing)
	}
	d.json(token, "DELETE", url+"/books", nil, 200)
	d.json(token, "DELETE", url+"/books", nil, 404)
}
