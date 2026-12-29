package provider_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
	"github.com/langgenius/dify/go-api/internal/provider/usecase"
)

func TestDynamicOptions(t *testing.T) {
	const path = ws + "plugin/parameters/dynamic-options"
	const preview = path + "-with-credentials"
	const query = path + "?parameter=branch&plugin_id=langgenius/demo&action=push&provider="
	const get = query + "demo&provider_type=tool"
	const trig = query + mock.Provider + "&provider_type=trigger&credential_id="
	ctx := t.Context()
	d := mock.New(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		switch c.Path {
		case "management/tool", "management/trigger":
			name := c.Query.Get("provider")
			schema := []obj{{"name": "token", "type": "secret-input"}}
			decl := obj{"identity": obj{"name": name}, "events": []obj{}, "subscription_constructor": obj{"credentials_schema": schema}}
			if name == "demo" {
				decl["credentials_schema"] = schema
			}
			mock.Reply(w, obj{"tenant_id": c.Tenant, "plugin_id": "langgenius/demo", "provider": name, "plugin_unique_identifier": mock.Identifier, "declaration": decl})
		case "dispatch/dynamic_select/fetch_parameter_options":
			data := c.Body["data"].(obj)
			if data["provider_action"] != "push" || data["parameter"] != "branch" || c.Plugin != "langgenius/demo" || c.Identifier != mock.Identifier {
				t.Error("invalid dispatch")
			}
			switch data["provider"] {
			case "error":
				_ = json.NewEncoder(w).Encode(obj{"code": 1, "message": "branch permission denied"})
			case "internal":
				_ = json.NewEncoder(w).Encode(obj{"code": -500, "message": "secret-token-leak"})
			default:
				mock.Send(w, obj{"options": []obj{{"value": 101, "label": obj{"en_US": "Branch 101"}, "show_on": []obj{{"variable": "mode", "value": "advanced"}}}}})
			}
		default:
			t.Error(c.Path)
			http.NotFound(w, r)
		}
	})
	var svc *usecase.Service
	c := serveConfigured(t, d, func(s *usecase.Service) { svc = s })
	c.Login()
	c.JSON("GET", path, nil, 422)
	c.JSON("POST", preview, obj{}, 422)
	mismatch := strings.Replace(get, "provider=demo", "provider=org/other/other", 1)
	c.JSON("GET", mismatch, nil, 400)
	c.JSON("GET", trig+uuid.NewString(), nil, 400)
	if len(d.Calls()) != 0 {
		t.Fatal("unexpected request before admission")
	}
	public := func(name string) string { return query + name + "&provider_type=tool" }
	result := c.JSON("GET", public("anonymous"), nil, 200)["options"].([]any)[0].(obj)
	if result["value"] != "101" || result["label"].(obj)["ja_JP"] != "Branch 101" || result["icon"] != nil || result["show_on"].([]any)[0].(obj)["variable"] != "mode" {
		t.Fatal(result)
	}
	last := func() obj {
		t.Helper()
		calls := d.Calls()
		v := calls[len(calls)-1]
		if v.Tenant != c.Tenant || v.Body["user_id"] != c.Account || v.Path != "dispatch/dynamic_select/fetch_parameter_options" {
			t.Fatal("bad dispatch identity")
		}
		return v.Body["data"].(obj)
	}
	if last()["credential_type"] != "unauthorized" || len(last()["credentials"].(obj)) != 0 {
		t.Fatal("unexpected anonymous credentials")
	}
	if got := c.JSON("GET", public("error"), nil, 400); got["code"] != "plugin_error" || got["message"] != "plugin daemon: branch permission denied, code: 1" {
		t.Fatal(got)
	}
	if got := c.JSON("GET", public("internal"), nil, 500); strings.Contains(got["message"].(string), "secret-token-leak") {
		t.Fatal("upstream error exposed")
	}
	if got := c.JSON("GET", get, nil, 400); got["code"] != "invalid_param" {
		t.Fatal(got)
	}
	sealed, err := svc.Vault.Encrypt(ctx, c.Tenant, domain.Credentials{"token": "original", "region": "west", "other": "omit"}, []string{"token"})
	if err != nil {
		t.Fatal(err)
	}
	db := c.Storage.PG
	tool, sub, draft := uuid.NewString(), uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, db, `INSERT INTO tool_builtin_providers(id,user_id,tenant_id,provider,credential_type,encrypted_credentials) VALUES($1,$2,$3,$4,'api-key',$5)`, tool, c.Account, c.Tenant, mock.Provider, sealed)
	pgtest.Exec(t, db, `INSERT INTO trigger_subscriptions(id,name,tenant_id,user_id,provider_id,endpoint_id,credential_type,credentials,parameters,properties,expires_at,credential_expires_at)
 VALUES($1,'sub',$2,$3,$4,$5,'api-key',$6::text::json,'{}','{}',-1,-1)`, sub, c.Tenant, c.Account, mock.Provider, sub, sealed)
	for _, url := range []string{get, get + "&credential_id=" + tool, trig + sub} {
		c.JSON("GET", url, nil, 200)
		if last()["credential_type"] != "api-key" || last()["credentials"].(obj)["token"] != "original" {
			t.Fatal("stored credentials not restored")
		}
	}
	c.JSON("GET", get+"&credential_id="+uuid.NewString(), nil, 400)
	input := obj{"plugin_id": "langgenius/demo", "provider": "demo", "action": "push", "parameter": "branch", "credential_id": sub, "credentials": obj{"token": domain.Hidden, "region": "east"}}
	c.JSON("POST", preview, input, 200)
	creds := last()["credentials"].(obj)
	if len(creds) != 2 || creds["token"] != "original" || creds["region"] != "east" {
		t.Fatal("wrong preview credentials")
	}
	c.JSON("GET", trig+sub, nil, 200)
	if last()["credentials"].(obj)["region"] != "west" {
		t.Fatal("preview persisted")
	}
	raw, _ := json.Marshal(domain.TriggerDraft{ID: draft, Tenant: c.Tenant, Owner: c.Account, Endpoint: draft, Provider: mock.Provider, Kind: "api-key", Credentials: domain.Credentials{"token": "draft"}, Properties: domain.Credentials{}, Parameters: obj{}})
	if err := c.Storage.Redis.Set(ctx, "trigger:subscription:builder:"+draft, raw, time.Minute).Err(); err != nil {
		t.Fatal(err)
	}
	c.JSON("GET", trig+draft, nil, 200)
	if last()["credentials"].(obj)["token"] != "draft" {
		t.Fatal("draft not used")
	}
	n := len(d.Calls())
	pgtest.Exec(t, db, "UPDATE tenant_account_joins SET role='normal' WHERE account_id=$1", c.Account)
	c.JSON("GET", get, nil, 403)
	c.JSON("POST", preview, input, 403)
	if len(d.Calls()) != n {
		t.Fatal("unauthorized dispatch")
	}
}
