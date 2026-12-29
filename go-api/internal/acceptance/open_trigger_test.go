package acceptance_test

import (
	"net/http"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

func triggerDaemon(t *testing.T) *mock.Daemon {
	t.Helper()
	return mock.New(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		schema := []object{{"name": "token", "type": "secret-input", "required": true}}
		ctor := object{"credentials_schema": schema, "parameters": []object{{"name": "mode", "type": "select", "description": object{"en_US": "Delivery mode"}, "options": []object{{"value": "push"}}}}}
		event := object{"identity": object{"name": "receive", "label": object{"en_US": "Received"}}}
		decl := object{"identity": object{"name": "demo"}, "subscription_constructor": ctor, "events": []object{event},
			"subscription_schema": []object{{"name": "sign", "type": "secret-input"}, {"name": "region", "type": "text-input"}}}
		row := object{"tenant_id": c.Tenant, "plugin_id": "langgenius/demo", "plugin_unique_identifier": mock.Identifier, "provider": "demo", "declaration": decl}
		switch c.Path {
		case "management/triggers":
			mock.Reply(w, []object{row})
		case "management/trigger":
			mock.Reply(w, row)
		default:
			t.Errorf("unexpected trigger call %s", c.Path)
			http.NotFound(w, r)
		}
	})
}

func TestOpenTriggerProvider(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, triggerDaemon(t))
	d.start("api")
	d.Login()
	read := d.openGrant("openapi:read", d.Tenant)
	url := openPrefix + "/workspaces/" + d.Tenant + "/trigger-providers"
	provider := url + "/" + mock.Provider
	list := provider + "/subscriptions"
	key := uuid.NewString()
	pgtest.Exec(t, db, `INSERT INTO trigger_subscriptions(id,name,tenant_id,user_id,provider_id,endpoint_id,credential_type,credentials,parameters,properties,expires_at,credential_expires_at)
 VALUES($1,'one',$2,$3,$4,'hook','unauthorized','{}','{}','{"region":"east"}',-1,-1)`, key, d.Tenant, d.Account, mock.Provider)
	page := d.json(read, "GET", url, nil, 200)
	row := page["data"].([]any)[0].(object)
	if len(row) != 7 || row["label"] != mock.Provider || row["event_count"] != float64(1) || row["plugin_id"] != "langgenius/demo" {
		t.Fatal(row)
	}
	d.json(read, "GET", url+"?page=0", nil, 422)
	info := d.json(read, "GET", provider, nil, 200)
	if len(info["subscriptions"].([]any)) != 1 || len(info["hints"].([]any)) != 2 || info["events"].([]any)[0].(object)["label"] != "Received" || info["parameter_form"].([]any)[0].(object)["placeholder"] != "Delivery mode" {
		t.Fatal(info)
	}
	got := d.json(read, "GET", list, nil, 200)
	if got["total"] != float64(1) || got["data"].([]any)[0].(object)["id"] != key {
		t.Fatal(got)
	}
	sub := d.json(read, "GET", url+"/demo/subscriptions/"+key, nil, 200)
	if len(sub) != 9 || sub["properties"].(object)["region"] != "east" || sub["provider"] != mock.Provider {
		t.Fatal(sub)
	}
	if missing := d.json(read, "GET", list+"/bad-id", nil, 404); missing["code"] != "trigger_subscription_not_found" {
		t.Fatal(missing)
	}
	pgtest.Exec(t, db, "UPDATE tenant_account_joins SET role='normal' WHERE account_id=$1", d.Account)
	info = d.json(read, "GET", provider, nil, 200)
	if len(info["subscriptions"].([]any)) != 0 || len(info["hints"].([]any)) != 0 || len(info["events"].([]any)) != 1 {
		t.Fatal(info)
	}
	d.json(read, "GET", list, nil, 403)
	d.json(read, "GET", list+"/"+key, nil, 403)
}
