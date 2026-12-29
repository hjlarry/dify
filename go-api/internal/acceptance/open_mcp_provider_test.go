package acceptance_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestOpenMCPProviders(t *testing.T) {
	pg := pgtest.Open(t)
	d := isolated(t, pg, modelDaemon(t))
	d.start("api")
	d.Login()
	token := d.settingsToken()
	read := d.openGrant("openapi:read", d.Tenant)
	url := openPrefix + "/workspaces/" + d.Tenant + "/mcp-providers"
	body := object{"name": "Library", "icon_type": "emoji", "icon": "M", "server_identifier": "library", "server_url": d.URL + "/private/path", "configuration": object{"sse_read_timeout": 120}, "authentication": object{"client_id": "test-client-id", "client_secret": "test-secret-value"}, "headers": object{"X-Api-Key": "test-header-value"}}
	d.json(read, "POST", url, body, 403)
	body["identity_mode"] = "off"
	d.json(token, "POST", url, body, 422)
	delete(body, "identity_mode")
	got := d.json(token, "POST", url, body, 201)
	raw, _ := json.Marshal(got)
	if len(got) != 13 || strings.Contains(string(raw), "test-") || strings.Contains(string(raw), "private") || got["is_team_authorization"] != false || len(got["tools"].([]any)) != 0 || got["server_url"] != d.URL+"/******" || got["configuration"].(object)["timeout"] != float64(30) {
		t.Fatal("unsafe or incomplete detail")
	}
	id := got["id"].(string)
	item := url + "/" + id
	d.json(read, "GET", item, nil, 200)
	d.json(read, "POST", item+":refresh", nil, 403)
	d.json(token, "POST", item+":refresh", nil, 400)
	other := uuid.NewString()
	pgtest.Exec(t, pg, "INSERT INTO tenants(id,name) VALUES($1,'Other')", other)
	pgtest.Exec(t, pg, "INSERT INTO tenant_account_joins(tenant_id,account_id,role) VALUES($1,$2,'owner')", other, d.Account)
	d.json(d.openGrant("openapi:read", other), "GET", strings.Replace(item, d.Tenant, other, 1), nil, 404)
	body["name"], body["authentication"], body["headers"], body["server_url"] = "Books", got["authentication"], got["masked_headers"], "[__HIDDEN__]"
	updated := d.json(token, "PUT", item, body, 200)
	if updated["name"] != "Books" || updated["authentication"].(object)["client_secret"] != got["authentication"].(object)["client_secret"] {
		t.Fatal("masked update")
	}
	d.json(read, "DELETE", item, nil, 403)
	d.json(token, "DELETE", item, nil, 200)
	if missing := d.json(read, "GET", item, nil, 404); missing["code"] != "provider_not_found" {
		t.Fatal(missing)
	}
}
