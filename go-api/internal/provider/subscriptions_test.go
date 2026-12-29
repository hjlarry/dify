package provider_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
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
	constructor := obj{"credentials_schema": schema, "parameters": []obj{{"name": "mode", "default": "push"}, {"name": "disabled", "default": false}, {"name": "zero", "default": 0}}}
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

func TestTriggerBuilderHTTP(t *testing.T) {
	const base = triggerRoot + "builder/"
	const okToken = "123456"
	d := mock.New(t, func(w http.ResponseWriter, r *http.Request, call mock.Call) {
		switch call.Path {
		case "management/trigger":
			mock.Reply(w, triggerMetadata(call))
		case "dispatch/trigger/validate_credentials":
			data := call.Body["data"].(obj)
			if call.Identifier != mock.Identifier || call.Plugin != "langgenius/demo" || data["provider"] != "demo" || call.Body["user_id"] == nil {
				t.Error("trigger identity")
			}
			mock.Send(w, obj{"result": data["credentials"].(obj)["token"] == okToken})
		default:
			t.Error(call.Path)
			http.NotFound(w, r)
		}
	})
	var svc *usecase.Service
	c := serveConfigured(t, d, func(s *usecase.Service) { svc = s })
	c.Auth.Config.TriggerURL = "https://hooks.example"
	c.Login()
	c.JSON("POST", base+"create", obj{"credential_type": "other"}, 400)
	first := c.JSON("POST", base+"create", obj{"credential_type": "api_key"}, 200)["subscription_builder"].(obj)
	id := first["id"].(string)
	if len(first) != 8 || uuid.Validate(id) != nil || first["endpoint"] != "https://hooks.example/triggers/plugin/"+id || first["credential_type"] != "api-key" || first["provider"] != mock.Provider || first["properties"].(obj)["region"] != "east" || len(first["parameters"].(obj)) != 1 || first["parameters"].(obj)["mode"] != "push" {
		t.Fatal(first)
	}
	c.JSON("POST", base+"update/"+id, obj{}, 422)
	updated := c.JSON("POST", base+"update/"+id, obj{"name": "branch", "credentials": obj{"token": okToken}}, 200)
	if updated["name"] != "branch" || updated["credentials"].(obj)["token"] != "12**56" {
		t.Fatal(updated)
	}
	verify := func(token string, status int) {
		t.Helper()
		reply := c.JSON("POST", base+"verify-and-update/"+id, obj{"name": "ignore", "credentials": obj{"token": token}}, status)
		if status == 200 && reply["verified"] != true {
			t.Fatal(reply)
		}
	}
	verify("wrong", 400)
	saved := c.JSON("GET", base+id, nil, 200)
	if saved["name"] != "branch" || saved["credentials"].(obj)["token"] != "wr*ng" {
		t.Fatal(saved)
	}
	verify(okToken, 200)
	manual := c.JSON("POST", base+"create", obj{}, 200)["subscription_builder"].(obj)
	if c.JSON("POST", base+"verify-and-update/"+manual["id"].(string), obj{}, 200)["verified"] != true {
		t.Fatal(manual)
	}
	db := c.Storage.PG
	sub := uuid.NewString()
	raw, err := svc.Vault.Encrypt(t.Context(), c.Tenant, domain.Credentials{"token": okToken}, []string{"token"})
	if err != nil {
		t.Fatal(err)
	}
	pgtest.Exec(t, db, `INSERT INTO trigger_subscriptions(id,name,tenant_id,user_id,provider_id,endpoint_id,credential_type,credentials,parameters,properties,expires_at,credential_expires_at) VALUES($1,'subscription',$2,$3,$4,$5,'api-key',$6::text::json,'{}','{}',-1,-1)`, sub, c.Tenant, c.Account, mock.Provider, sub, raw)
	for _, token := range []string{domain.Hidden, "bad", domain.Hidden} {
		want := 200
		if token == "bad" {
			want = 400
		}
		c.JSON("POST", triggerRoot+"verify/"+sub, obj{"credentials": obj{"token": token}}, want)
	}
	n := len(d.Calls())
	foreign := strings.Replace(triggerRoot, mock.Provider, "org/other/demo", 1)
	c.JSON("POST", foreign+"verify/"+sub, obj{"credentials": obj{}}, 404)
	c.JSON("GET", foreign+"builder/"+id, nil, 404)
	c.JSON("POST", foreign+"builder/update/"+id, obj{"name": "other"}, 404)
	if len(d.Calls()) != n {
		t.Fatal("foreign draft reached provider")
	}
}

func TestTriggerSubscriptionLifecycle(t *testing.T) {
	const base = triggerRoot + "builder/"
	var rejected atomic.Bool
	var subscribed, removed atomic.Int32
	d := mock.New(t, func(w http.ResponseWriter, r *http.Request, call mock.Call) {
		if call.Path == "management/trigger" {
			mock.Reply(w, triggerMetadata(call))
			return
		}
		data := call.Body["data"].(obj)
		if call.Identifier != mock.Identifier || data["provider"] != "demo" || data["credential_type"] != "api-key" || data["credentials"].(obj)["token"] != "protected-value" {
			t.Error("bad subscription dispatch")
		}
		switch call.Path {
		case "dispatch/trigger/subscribe":
			n := subscribed.Add(1)
			token := "signature"
			if n > 1 {
				token = domain.Hidden
			}
			if !strings.HasPrefix(data["endpoint"].(string), "https://host/triggers/plugin/") {
				t.Error("bad endpoint")
			}
			mock.Send(w, obj{"subscription": obj{"endpoint": data["endpoint"], "expires_at": n + 100, "properties": obj{"sign": token, "region": data["parameters"].(obj)["mode"]}}})
		case "dispatch/trigger/unsubscribe":
			removed.Add(1)
			if !rejected.Load() && data["subscription"].(obj)["properties"].(obj)["sign"] != "signature" {
				t.Error("original property unavailable")
			}
			mock.Send(w, obj{"subscription": obj{"success": !rejected.Load()}})
		default:
			t.Error(call.Path)
			http.NotFound(w, r)
		}
	})
	c := serve(t, d)
	c.Auth.Config.TriggerURL = "https://host"
	c.Login()
	makeDraft := func(kind string) string {
		return c.JSON("POST", base+"create", obj{"credential_type": kind}, 200)["subscription_builder"].(obj)["id"].(string)
	}
	id := makeDraft("api-key")
	c.JSON("POST", base+"update/"+id, obj{"credentials": obj{"token": "protected-value"}}, 200)
	result := c.JSON("POST", base+"build/"+id, obj{"name": "sub", "credentials": obj{"token": "ignored"}}, 200)
	if result["result"] != "success" || subscribed.Load() != 1 {
		t.Fatal(result)
	}
	c.JSON("GET", base+id, nil, 404)
	c.JSON("POST", base+"build/"+id, obj{"name": "sub"}, 404)
	read := func() obj {
		raw := c.Do("GET", "/console/api/"+triggerRoot+"list", "", nil, 200)
		var rows []obj
		if json.Unmarshal(raw, &rows) != nil || len(rows) != 1 {
			t.Fatal("unexpected subscription count")
		}
		return rows[0]
	}
	const prefix = ws + "trigger-provider/"
	path := prefix + id + "/subscriptions/"
	c.JSON("POST", path+"update", obj{"name": "renamed"}, 200)
	if subscribed.Load() != 1 || removed.Load() != 0 || read()["name"] != "renamed" {
		t.Fatal("rename changed remote subscription")
	}
	rejected.Store(true)
	change := obj{"parameters": obj{"mode": "pull"}, "credentials": obj{"token": domain.Hidden}}
	if got := c.JSON("POST", path+"update", change, 502); got["code"] != "trigger_subscription_provider_error" || read()["parameters"].(obj)["mode"] != "push" || subscribed.Load() != 1 {
		t.Fatal(got)
	}
	rejected.Store(false)
	c.JSON("POST", path+"update", change, 200)
	row := read()
	if row["parameters"].(obj)["mode"] != "pull" || row["properties"].(obj)["sign"] != "si*****re" || subscribed.Load() != 2 || removed.Load() != 2 {
		t.Fatal(row)
	}
	var sealed bool
	if err := c.Storage.PG.QueryRow(t.Context(), `SELECT credentials->>'token'<>'protected-value' AND properties->>'sign'<>'signature' AND expires_at=102 FROM trigger_subscriptions WHERE id=$1`, id).Scan(&sealed); err != nil || !sealed {
		t.Fatal("incorrect persisted subscription", err)
	}
	manual := makeDraft("unauthorized")
	if got := c.JSON("POST", base+"build/"+manual, obj{"name": "renamed"}, 409); got["code"] != "trigger_subscription_name_conflict" {
		t.Fatal(got)
	}
	c.JSON("POST", base+"build/"+manual, obj{"name": "manual", "properties": obj{"sign": "manual-value"}}, 200)
	c.JSON("POST", prefix+manual+"/subscriptions/update", obj{"properties": obj{"sign": domain.Hidden}}, 200)
	pgtest.Exec(t, c.Storage.PG, "UPDATE tenant_account_joins SET role='editor' WHERE account_id=$1", c.Account)
	c.JSON("POST", path+"delete", nil, 403)
	pgtest.Exec(t, c.Storage.PG, "UPDATE tenant_account_joins SET role='owner' WHERE account_id=$1", c.Account)
	rejected.Store(true)
	c.JSON("POST", path+"delete", nil, 200)
	c.JSON("POST", path+"delete", nil, 404)
	row = read()
	if row["id"] != manual || row["properties"].(obj)["sign"] != "ma********ue" || removed.Load() != 3 {
		t.Fatal(row)
	}
	c.JSON("POST", prefix+manual+"/subscriptions/delete", nil, 200)
	if removed.Load() != 3 {
		t.Fatal("manual trigger called provider")
	}
}
