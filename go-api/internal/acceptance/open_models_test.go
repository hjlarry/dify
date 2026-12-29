package acceptance_test

import (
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
