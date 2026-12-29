package trigger_test

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
	"github.com/langgenius/dify/go-api/internal/trigger/repo"
)

type obj = map[string]any

func triggerDeclaration(c mock.Call) obj {
	return obj{"tenant_id": c.Tenant, "provider": "alerts", "plugin_id": "org/alerts", "plugin_unique_identifier": testPlugin,
		"declaration": obj{"identity": obj{"name": "alerts", "icon": "alert.svg", "icon_dark": "dark.svg"},
			"subscription_constructor": obj{"credentials_schema": []obj{{"name": "token", "type": "secret-input"}}},
			"subscription_schema":      []obj{{"name": "key", "type": "secret-input"}},
			"events":                   []obj{{"identity": obj{"name": "incident"}, "parameters": []obj{{"name": "severity", "type": "number"}}}}}}
}

func callbackResult(events ...string) obj {
	if events == nil {
		events = []string{}
	}
	return obj{"events": events, "user_id": "sender", "payload": obj{"from": "signed"},
		"response": hex.EncodeToString([]byte("HTTP/1.1 202 Accepted\r\nContent-Type: text/plain\r\nSet-Cookie: a=b\r\nSet-Cookie: c=d\r\n\r\nok\x00"))}
}

func TestPluginEndpoint(t *testing.T) {
	var mode atomic.Value
	mode.Store("ready")
	daemon := mock.New(t, func(w http.ResponseWriter, _ *http.Request, c mock.Call) {
		switch c.Path {
		case "management/trigger":
			if mode.Load() == "missing" {
				_ = json.NewEncoder(w).Encode(obj{"code": -1, "message": `{"error_type":"PluginNotFoundError"}`})
				return
			}
			mock.Reply(w, triggerDeclaration(c))
		case "dispatch/trigger/dispatch_event":
			if c.Plugin != "org/alerts" || c.Identifier != testPlugin || c.Body["user_id"] != nil {
				t.Error("unscoped plugin dispatch")
			}
			result := callbackResult()
			switch mode.Load() {
			case "mixed":
				result = callbackResult("incident", "unexpected")
			case "accepted":
				result = callbackResult("incident")
			case "bad":
				result = callbackResult("incident")
				result["response"] = "deadbeef"
			case "private":
				_ = json.NewEncoder(w).Encode(obj{"code": 12, "message": "sensitive details"})
				return
			}
			mock.Send(w, result)
		default:
			t.Errorf("unexpected call %s", c.Path)
		}
	})
	h := hooksAt(t, daemon.URL, mock.Key)
	_, sub, endpoint := h.subscription(t)
	ctx := t.Context()
	db := h.Storage.PG
	for _, invalid := range []string{"not-an-id", uuid.NewString(), strings.ToUpper(endpoint), "12345678-1234-1234-9234-123456789abc"} {
		w := h.call(t, "POST", "plugin/"+invalid, "", "", 404, false)
		if w.Body.String() != `{"error":"Endpoint not found"}` || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal(w.Body.String())
		}
	}
	if len(daemon.Calls()) != 0 {
		t.Fatal("plugin reached without subscription")
	}
	path := "plugin/" + endpoint + "?q=%E4%B8%AD?"
	for _, method := range []string{"GET", "POST", "PATCH", "PUT", "DELETE", "OPTIONS", "HEAD"} {
		w := h.call(t, method, path, "application/octet-stream", "a\x00b", 202, false)
		if w.Header().Get("Content-Type") != "text/plain" || len(w.Header().Values("Set-Cookie")) != 2 || method == "HEAD" && w.Body.Len() != 0 || method != "HEAD" && w.Body.String() != "ok\x00" {
			t.Fatal(method, w.Header(), w.Body.String())
		}
	}
	for _, tc := range []struct {
		mode    string
		status  int
		message string
	}{
		{"missing", 404, "Trigger provider not found"}, {"mixed", 400, "undeclared trigger event"}, {"bad", 400, "Invalid webhook request"}, {"private", 400, "Invalid webhook request"},
	} {
		mode.Store(tc.mode)
		w := h.call(t, "POST", path, "", "", tc.status, false)
		if !strings.Contains(w.Body.String(), tc.message) || strings.Contains(w.Body.String(), "sensitive") {
			t.Fatal(w.Body.String())
		}
	}
	var count int
	if err := db.QueryRow(ctx, "SELECT count(*) FROM go_trigger_callbacks").Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
	encrypt := func(k, v string) string {
		raw, err := h.engine.Providers.Vault.Encrypt(ctx, h.Tenant, provider.Credentials{k: v}, []string{k})
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	pgtest.Exec(t, db, `UPDATE trigger_subscriptions SET credential_type='api-key',credentials=$1,properties=$2 WHERE id=$3`, encrypt("token", "auth-value"), encrypt("key", "signature-value"), sub)
	mode.Store("accepted")
	h.call(t, "PATCH", path, "application/octet-stream", "a\x00b", 202, false)
	calls := daemon.Calls()
	data := calls[len(calls)-1].Body["data"].(obj)
	subscription := data["subscription"].(obj)
	if data["credentials"].(obj)["token"] != "auth-value" || subscription["properties"].(obj)["key"] != "signature-value" || subscription["endpoint"] != "https://receive.test/triggers/plugin/"+endpoint || subscription["parameters"].(obj)["filter"] != "test" {
		t.Fatal("subscription runtime was not reconstructed")
	}
	wire, err := hex.DecodeString(data["raw_http_request"].(string))
	if err != nil || !bytes.HasPrefix(wire, []byte("PATCH /triggers/"+path+" HTTP/1.1\r\n")) || !bytes.Contains(wire, []byte("X-Trace: native\r\n")) || !bytes.HasSuffix(wire, []byte("\r\n\r\na\x00b")) {
		t.Fatal("request reconstruction", err)
	}
	store := repo.Store{Pool: db}
	task, ok, err := store.ClaimPlugin(ctx, 60)
	if err != nil || !ok || task.Event != "incident" {
		t.Fatal(task.Event, ok, err)
	}
	event, err := store.Callback(ctx, h.Tenant, task.Callback, false)
	if err != nil || !bytes.Equal(wire, event.Raw) || event.Payload["from"] != "signed" || event.Session != "sender" {
		t.Fatal("bad callback", err)
	}
	if _, ok, err := store.ClaimPlugin(ctx, 60); err != nil || ok {
		t.Fatal("unexpected extra task", err)
	}
	pgtest.Exec(t, db, "UPDATE trigger_subscriptions SET credentials='{\"token\":\"invalid\"}' WHERE id=$1", sub)
	w := h.call(t, "GET", path, "", "", 500, false)
	if w.Body.String() != "Failed to get subscription by endpoint" {
		t.Fatal(w.Body.String())
	}
	if got := daemon.Calls(); got[len(got)-1].Path != "management/trigger" {
		t.Fatal("dispatched with unreadable credentials")
	}
}

func TestTriggerValidationCallback(t *testing.T) {
	var fail atomic.Bool
	daemon := mock.New(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		switch c.Path {
		case "management/trigger":
			mock.Reply(w, triggerDeclaration(c))
		case "dispatch/trigger/dispatch_event":
			data := c.Body["data"].(obj)
			sub := data["subscription"].(obj)
			if data["credential_type"] != "unauthorized" || len(data["credentials"].(obj)) != 0 || c.Body["user_id"] != nil || c.Identifier != testPlugin || len(sub["parameters"].(obj)) != 0 || sub["properties"].(obj)["key"] != "verification" || uuid.Validate(sub["endpoint"].(string)) != nil {
				t.Error("validation sent a runtime credential or mismatched endpoint")
			}
			if fail.Load() {
				_ = json.NewEncoder(w).Encode(obj{"code": -500, "message": "private"})
				return
			}
			mock.Send(w, callbackResult("incident"))
		default:
			t.Error(c.Path)
			http.NotFound(w, r)
		}
	})
	h := hooksAt(t, daemon.URL, mock.Key)
	const base = "workspaces/current/trigger-provider/org/alerts/alerts/subscriptions/builder/"
	first := h.JSON("POST", base+"create", obj{"credential_type": "api-key"}, 200)["subscription_builder"].(obj)
	id := first["id"].(string)
	h.JSON("POST", base+"update/"+id, obj{"credentials": obj{"token": "private"}, "properties": obj{"key": "verification"}, "parameters": obj{"hidden": "skip"}}, 200)
	logs := func() []any { return h.JSON("GET", base+"logs/"+id, nil, 200)["logs"].([]any) }
	if len(logs()) != 0 {
		t.Fatal("stale verification logs")
	}
	for i := range 11 {
		body := strings.Repeat("x", i+1)
		w := h.call(t, "POST", "plugin/"+id+"?q=1", "text/plain", body, 202, false)
		if w.Body.String() != "ok\x00" || len(w.Header().Values("Set-Cookie")) != 2 {
			t.Fatal("bad validation reply")
		}
	}
	fail.Store(true)
	w := h.call(t, "GET", "plugin/"+id, "", "", 500, false)
	if w.Body.String() != "An internal error has occurred." {
		t.Fatal("provider error leaked")
	}
	entries := logs()
	if len(entries) != 10 {
		t.Fatal(len(entries))
	}
	firstLog := entries[0].(obj)
	input := firstLog["request"].(obj)
	if firstLog["endpoint"] != id || input["data"] != "xxx" || input["method"] != "POST" || !strings.HasSuffix(input["url"].(string), id+"?q=1") || input["headers"].(obj)["X-Trace"] != "native" || firstLog["response"].(obj)["status_code"] != float64(202) || entries[9].(obj)["response"].(obj)["status_code"] != float64(500) {
		t.Fatal(entries)
	}
	var n int
	if err := h.Storage.PG.QueryRow(t.Context(), "SELECT count(*) FROM go_trigger_callbacks").Scan(&n); err != nil || n != 0 {
		t.Fatal("validation reached workflow", n, err)
	}
	h.JSON("GET", strings.Replace(base, "org/alerts/alerts", "org/other/other", 1)+"logs/"+id, nil, 404)
	h.Storage.Redis.Del(t.Context(), "trigger:subscription:builder:"+id)
	h.call(t, "GET", "plugin/"+id, "", "", 404, false)
	h.JSON("GET", base+"logs/"+id, nil, 404)
}
