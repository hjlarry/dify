package adapter_test

import (
	"errors"
	"net/http"
	"slices"
	"testing"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

func TestTriggerDeclarations(t *testing.T) {
	d := dispatch()
	type obj = domain.Object
	secret := func(k string) []obj {
		return []obj{{"name": k, "type": "secret-input"}, {"name": "name", "type": "text-input"}}
	}
	row := func() obj {
		return obj{"tenant_id": d.Tenant, "plugin_id": d.ID.Plugin, "provider": d.ID.Name, "plugin_unique_identifier": d.Identifier, "declaration": obj{
			"identity": obj{"name": d.ID.Name}, "subscription_schema": secret("signing_key"),
			"subscription_constructor": obj{"credentials_schema": secret("token"), "oauth_schema": obj{"credentials_schema": secret("access_token")}},
			"events":                   []obj{{"identity": obj{"name": "issue"}}},
		}}
	}
	c, _ := newClient(t, func(w http.ResponseWriter, r *http.Request, call mock.Call) {
		if call.Tenant != d.Tenant || call.Method != "GET" {
			t.Error("scope")
		}
		switch call.Path {
		case "management/trigger":
			if r.URL.Query().Get("provider") != d.ID.Name || r.URL.Query().Get("plugin_id") != d.ID.Plugin {
				t.Error(r.URL)
			}
			mock.Reply(w, row())
		case "management/triggers":
			if r.URL.Query().Get("page_size") != "256" {
				t.Error(r.URL)
			}
			mock.Reply(w, []obj{row()})
		default:
			t.Error(call.Path)
		}
	})
	p, err := c.TriggerProvider(t.Context(), d.Tenant, d.ID)
	if err != nil || p.ID != d.ID || p.Identifier != d.Identifier {
		t.Fatal(p.ID, err)
	}
	event, ok := p.Event("issue")
	if !ok || event["identity"].(obj)["provider"] != d.ID.String() {
		t.Fatal(event)
	}
	for kind, want := range map[string][]string{"properties": {"signing_key"}, "api-key": {"token"}, "oauth2": {"access_token"}, "unauthorized": nil} {
		fields, err := p.Fields(kind)
		if err != nil || !slices.Equal(domain.Secrets(fields), want) {
			t.Fatal(kind, fields, err)
		}
	}
	list, err := c.TriggerProviders(t.Context(), d.Tenant)
	if err != nil || len(list) != 1 || list[0].ID != p.ID {
		t.Fatal(list, err)
	}
	for k, v := range (obj{"tenant_id": d.App, "provider": "wrong", "plugin_unique_identifier": "elsewhere/plugin:1@fake", "declaration": obj{"identity": obj{"name": d.ID.Name}, "events": []obj{{"identity": obj{}}}}}) {
		bad := row()
		bad[k] = v
		c, _ := newClient(t, func(w http.ResponseWriter, _ *http.Request, _ mock.Call) { mock.Reply(w, bad) })
		if _, err := c.TriggerProvider(t.Context(), d.Tenant, d.ID); !errors.Is(err, domain.ErrProtocol) {
			t.Fatal(k, err)
		}
	}
}

func TestTriggerRefreshProtocol(t *testing.T) {
	type obj = domain.Object
	d := dispatch()
	old := domain.TriggerRegistration{Endpoint: "https://host/triggers/plugin/abc", Parameters: obj{"region": "eu"}, Properties: domain.Credentials{"signature": "old"}, Expires: 120}
	c, _ := newClient(t, func(w http.ResponseWriter, r *http.Request, call mock.Call) {
		if call.Path != "dispatch/trigger/refresh" || call.Tenant != d.Tenant || call.Body["user_id"] != "system" || call.Body["app_id"] != nil || call.Identifier != d.Identifier || call.Plugin != d.ID.Plugin {
			t.Error("incorrect refresh context")
		}
		data := call.Body["data"].(obj)
		sub := data["subscription"].(obj)
		if data["provider"] != d.ID.Name || data["credential_type"] != d.CredentialType || data["credentials"].(obj)["api_key"] != d.Credentials["api_key"] || sub["parameters"].(obj)["region"] != "eu" || sub["properties"].(obj)["signature"] != "old" || sub["endpoint"] != old.Endpoint || sub["expires_at"] != float64(120) {
			t.Error("bad refresh payload")
		}
		mock.Send(w, obj{"subscription": obj{"endpoint": sub["endpoint"], "properties": obj{"signature": "new"}, "expires_at": 3600}})
	})
	fresh, err := c.RefreshTrigger(t.Context(), d, old)
	if err != nil || fresh.Expires != 3600 || fresh.Properties["signature"] != "new" || fresh.Endpoint != old.Endpoint {
		t.Fatal("unexpected refreshed subscription", err)
	}
	for _, sub := range []obj{
		{"endpoint": old.Endpoint, "properties": obj{}},
		{"endpoint": old.Endpoint, "expires_at": 3600},
		{"properties": obj{}, "expires_at": 3600},
		{"properties": obj{}, "endpoint": old.Endpoint, "expires_at": 1 << 32},
	} {
		broken, _ := newClient(t, func(w http.ResponseWriter, r *http.Request, call mock.Call) { mock.Send(w, obj{"subscription": sub}) })
		if _, err := broken.RefreshTrigger(t.Context(), d, old); !errors.Is(err, domain.ErrProtocol) {
			t.Fatal("malformed renewal accepted", err)
		}
	}
}
