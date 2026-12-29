package provider_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
	"github.com/langgenius/dify/go-api/internal/provider/usecase"
)

const triggerRoot = ws + "trigger-provider/" + mock.Provider + "/subscriptions/"

func triggerMetadata(c mock.Call) obj {
	schema := []obj{{"type": "secret-input", "name": "token", "required": true}}
	constructor := obj{"credentials_schema": schema, "parameters": []obj{{"name": "mode", "default": "push"}, {"name": "disabled", "default": false}}}
	declaration := obj{"identity": obj{"name": "demo"}, "events": []obj{}, "subscription_constructor": constructor,
		"subscription_schema": []obj{{"name": "sign", "type": "secret-input"}, {"name": "region", "type": "text-input", "default": "east"}}}
	return obj{"tenant_id": c.Tenant, "plugin_id": "langgenius/demo", "provider": "demo", "plugin_unique_identifier": mock.Identifier, "declaration": declaration}
}

func TestTriggerSubscriptionList(t *testing.T) {
	d := mock.New(t, func(w http.ResponseWriter, r *http.Request, call mock.Call) {
		if call.Path != "management/trigger" {
			t.Error(call.Path)
			http.NotFound(w, r)
			return
		}
		mock.Reply(w, triggerMetadata(call))
	})
	var svc *usecase.Service
	c := serveConfigured(t, d, func(s *usecase.Service) { svc = s })
	c.Auth.Config.TriggerURL = "https://hooks.example/v1/"
	c.Login()
	db := c.Storage.PG
	pgtest.Exec(t, db, "UPDATE tenant_account_joins SET role='editor' WHERE account_id=$1", c.Account)
	const path = "/console/api/" + triggerRoot + "list"
	if raw := c.Do("GET", path, "", nil, 200); strings.TrimSpace(string(raw)) != "[]" || len(d.Calls()) != 0 {
		t.Fatal("unexpected provider lookup")
	}
	encrypt := func(k, v string) string {
		data, err := svc.Vault.Encrypt(t.Context(), c.Tenant, domain.Credentials{k: v}, []string{k})
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	id := uuid.NewString()
	pgtest.Exec(t, db, `INSERT INTO trigger_subscriptions(id,name,tenant_id,user_id,provider_id,endpoint_id,credential_type,credentials,parameters,properties,expires_at,credential_expires_at)
 VALUES($1,'one',$2,$3,$4,'hook','api-key',$5::text::json,'{"region":"east"}',$6::text::json,-1,-1)`, id, c.Tenant, c.Account, mock.Provider, encrypt("token", "api-value"), encrypt("sign", "signed-token"))
	raw := c.Do("GET", path, "", nil, 200)
	var rows []obj
	if json.Unmarshal(raw, &rows) != nil || len(rows) != 1 || strings.Contains(string(raw), "api-value") || strings.Contains(string(raw), "signed-token") {
		t.Fatal("invalid masking")
	}
	row := rows[0]
	if len(row) != 9 || row["id"] != id || row["endpoint"] != "https://hooks.example/v1/triggers/plugin/hook" || row["parameters"].(obj)["region"] != "east" || row["credentials"].(obj)["token"] != "ap*****ue" || row["properties"].(obj)["sign"] != "si********en" || row["workflows_in_use"] != float64(0) {
		t.Fatal(row)
	}
	pgtest.Exec(t, db, "UPDATE tenant_account_joins SET role='normal' WHERE account_id=$1", c.Account)
	c.Do("GET", path, "", nil, 403)
	if len(d.Calls()) != 1 {
		t.Fatal("unexpected provider access")
	}
}
