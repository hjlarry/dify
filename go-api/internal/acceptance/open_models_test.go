package acceptance_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

func TestOpenModelDefault(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.start("api")
	d.Login()
	token := d.settingsToken()
	path := openPrefix + "/workspaces/" + d.Tenant + "/default-models/"
	read := d.openGrant("openapi:read", d.Tenant)
	write := d.openGrant("openapi:write", d.Tenant)
	if got := d.json(read, "GET", path+"llm", nil, 200); len(got) != 3 || got["model_type"] != "llm" || got["provider"] != nil || got["model"] != nil {
		t.Fatal(got)
	}
	if got := d.json(token, "GET", path+"chat", nil, 422); got["code"] != "invalid_param" {
		t.Fatal(got)
	}
	payload := object{"provider": mock.Provider, "model": "test-chat"}
	d.json(read, "PUT", path+"llm", payload, 403)
	d.json(write, "PUT", path+"llm", object{"model": "test-chat", "other": false}, 422)
	if got := d.json(write, "PUT", path+"llm", payload, 400); got["message"] != "Model test-chat does not exist." {
		t.Fatal(got)
	}
	d.JSON("POST", current+"model-providers/"+mock.Provider+"/credentials", object{"credentials": object{"api_key": "open-test"}}, 201)
	pgtest.Exec(t, db, "INSERT INTO tenant_default_models(tenant_id,provider_name,model_name,model_type) VALUES ($1,'example/vector/vector','vector','text-embedding')", d.Tenant)
	got := d.json(write, "PUT", path+"llm", payload, 200)
	if got["provider"] != mock.Provider || got["model"] != "test-chat" || got["model_type"] != "llm" {
		t.Fatal(got)
	}
	d.json(token, "PUT", path+"llm", object{"provider": "missing", "model": "test-chat"}, 400)
	if got := d.json(token, "GET", path+"text-embedding", nil, 200); got["model"] != "vector" {
		t.Fatal(got)
	}
	pgtest.Exec(t, db, "UPDATE tenant_account_joins SET role='normal' WHERE tenant_id=$1 AND account_id=$2", d.Tenant, d.Account)
	d.json(token, "PUT", path+"llm", payload, 403)
	if got := d.json(token, "GET", path+"llm", nil, 200); got["provider"] != mock.Provider || got["model"] != "test-chat" {
		t.Fatal(got)
	}
}

func TestOpenModels(t *testing.T) {
	db := pgtest.Open(t)
	daemon := mock.New(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		embed := object{"model": "vector", "model_type": "text-embedding", "label": object{"zh_Hans": "向量模型", "en_US": "Vector"}, "fetch_from": "predefined-model"}
		old := object{"model": "retired", "model_type": "llm", "deprecated": true}
		if !mock.Models(w, c, embed, old) {
			t.Errorf("unexpected request %s", c.Path)
		}
	})
	d := isolated(t, db, daemon)
	d.start("api")
	d.Login()
	token := d.openGrant("openapi:read", d.Tenant)
	path := openPrefix + "/workspaces/" + d.Tenant + "/models"
	list := func(query string) object {
		t.Helper()
		return d.json(token, "GET", path+query, nil, 200)
	}
	d.json(token, "GET", path+"?model_type=embed", nil, 422)
	d.json(token, "GET", path+"?other=y", nil, 422)
	pgtest.Exec(t, db, "UPDATE accounts SET interface_language='zh-Hans' WHERE id=$1", d.Account)
	first := list("?limit=1")
	if first["total"] != float64(2) || first["has_more"] != true || len(first["hints"].([]any)) != 1 || first["hints"].([]any)[0].(object)["op"] != "describe.model_provider" {
		t.Fatal(first)
	}
	row := first["data"].([]any)[0].(object)
	if row["model"] != "test-chat" || row["status"] != "no-configure" || row["node_model"].(object)["mode"] != "chat" || row["node_model"].(object)["provider"] != mock.Provider {
		t.Fatal(row)
	}
	second := list("?query=向量&model_type=text-embedding")
	if second["total"] != float64(1) {
		t.Fatal(second)
	}
	row = second["data"].([]any)[0].(object)
	if row["node_model"] != nil || row["label"] != "向量模型" || len(row["features"].([]any)) != 0 {
		t.Fatal(row)
	}
	if other := list("?provider=unknown"); other["total"] != float64(0) || len(other["hints"].([]any)) != 0 {
		t.Fatal(other)
	}
	d.openModel()
	active := list("?provider=" + mock.Provider + "&query=TeSt")
	if active["data"].([]any)[0].(object)["status"] != "active" || len(active["hints"].([]any)) != 0 {
		t.Fatal(active)
	}
	d.JSON("PATCH", current+"model-providers/"+mock.Provider+"/models/disable", object{"model": "test-chat", "model_type": "llm"}, 200)
	disabled := list("?model_type=llm")
	if disabled["data"].([]any)[0].(object)["status"] != "disabled" || len(disabled["hints"].([]any)) != 1 {
		t.Fatal(disabled)
	}
	if page := list("?page=2&limit=1"); page["has_more"] != false || len(page["hints"].([]any)) != 0 {
		t.Fatal(page)
	}
}

func TestOpenProviderDescription(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.start("api")
	d.Login()
	token := d.openGrant("openapi:read", d.Tenant)
	base := openPrefix + "/workspaces/" + d.Tenant + "/model-providers/"
	if got := d.json(token, "GET", base+"other/demo/missing", nil, 404); got["code"] != "provider_not_found" {
		t.Fatal(got)
	}
	for _, name := range []string{mock.Provider, "demo", "langgenius%2Fdemo%2Fdemo"} {
		got := d.json(token, "GET", base+name, nil, 200)
		form := got["credential_form"].([]any)
		hints := got["hints"].([]any)
		if got["configured"] != false || got["active_credential"] != nil || len(form) != 2 || got["provider"] != mock.Provider || len(hints) != 2 || hints[0].(object)["op"] != "create.model_provider.credential" {
			t.Fatal(got)
		}
		field := form[0].(object)
		if len(field) != 7 || field["label"] != "API key" || field["name"] != "api_key" || field["type"] != "secret-input" || field["required"] != true || field["options"] != nil || len(field["show_on"].([]any)) != 0 {
			t.Fatal(field)
		}
	}
	d.openModel()
	pgtest.Exec(t, db, `INSERT INTO provider_credentials(tenant_id,provider_name,credential_name,encrypted_config,user_id,visibility) VALUES($1,$2,'other user','not-visible',gen_random_uuid(),'partial_members')`, d.Tenant, mock.Provider)
	raw, _ := d.service(token, "GET", base+mock.Provider, nil, 200)
	for _, secret := range []string{"encrypted_config", "not-visible", "other user", "open-test"} {
		if strings.Contains(string(raw), secret) {
			t.Fatal("credential data disclosed")
		}
	}
	var got object
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	creds := got["credentials"].([]any)
	if got["configured"] != true || len(creds) != 1 || len(creds[0].(object)) != 2 || creds[0].(object)["id"] != got["active_credential"].(object)["id"] || len(got["hints"].([]any)) != 1 {
		t.Fatal(got)
	}
}

func TestOpenModelSettings(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.start("api")
	d.Login()
	d.openModel()
	token := d.settingsToken()
	read := d.openGrant("openapi:read", d.Tenant)
	base := openPrefix + "/workspaces/" + d.Tenant
	path := base + "/model-providers/" + mock.Provider + "/models/settings"
	query := path + "?model=test-chat&model_type=llm&config_from=predefined-model"
	check := func(want bool) {
		t.Helper()
		got := d.json(read, "GET", query, nil, 200)
		if got["enabled"] != want || len(got) != 4 || got["model"] != "test-chat" {
			t.Fatal(got)
		}
		status := d.json(token, "GET", base+"/models?model_type=llm", nil, 200)["data"].([]any)[0].(object)["status"]
		if want && status != "active" || !want && status != "disabled" {
			t.Fatal(status)
		}
	}
	if b, _ := d.service(read, "GET", openPrefix+"/_catalog", nil, 200); strings.Contains(string(b), "load_balancing") || strings.Contains(string(b), "load-balancing") {
		t.Fatal("unsupported setting advertised")
	}
	check(true)
	payload := object{"model": "test-chat", "model_type": "llm", "config_from": "predefined-model", "enabled": false}
	d.json(read, "PUT", path, payload, 403)
	d.json(token, "GET", path+"?model=a&model_type=llm", nil, 422)
	d.json(token, "PUT", path, payload, 200)
	check(false)
	payload["enabled"] = true
	for _, bad := range []object{{"enabled": true, "entries": []any{}}, {"enabled": false, "entries": []object{{"credential_id": nil, "enabled": true}}}} {
		payload["load_balancing"] = bad
		d.json(token, "PUT", path, payload, 422)
	}
	check(false)
	payload["load_balancing"] = object{"enabled": false, "entries": []any{}}
	d.json(token, "PUT", path, payload, 200)
	check(true)
	pgtest.Exec(t, db, "UPDATE tenant_account_joins SET role='editor' WHERE tenant_id=$1 AND account_id=$2", d.Tenant, d.Account)
	d.json(token, "GET", query, nil, 403)
	d.json(token, "PUT", path, payload, 403)
}
