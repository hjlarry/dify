package acceptance_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

func TestOpenModelCredentials(t *testing.T) {
	db := pgtest.Open(t)
	var restored atomic.Int32
	daemon := mock.New(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		if strings.HasPrefix(c.Path, "dispatch/model/validate_") {
			value := c.Body["data"].(object)["credentials"].(object)
			if value["api_key"] == "opaque-first" && value["endpoint"] == "changed" {
				restored.Add(1)
			}
		}
		if !mock.Model(w, c) {
			t.Error(c.Path)
			http.NotFound(w, r)
		}
	})
	d := isolated(t, db, daemon)
	d.start("api")
	d.Login()
	token := d.settingsToken()
	read := d.openGrant("openapi:read", d.Tenant)
	root := openPrefix + "/workspaces/" + d.Tenant + "/model-providers/" + mock.Provider
	call := func(method, path string, input object, status int) object {
		t.Helper()
		raw, _ := d.service(token, method, path, input, status)
		if strings.Contains(string(raw), "opaque-") || strings.Contains(string(raw), "encrypted_config") {
			t.Fatal("credential leaked")
		}
		var got object
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	for _, custom := range []bool{false, true} {
		path, query := root+"/credentials", ""
		op := "set.model_provider.credential"
		var ref object
		if custom {
			path, query = root+"/models/credentials", "?model=custom&model_type=llm"
			op = "set.model.credential"
			ref = object{"model": "custom", "model_type": "llm"}
		}
		payload := func(secret string) object {
			in := object{"credentials": object{"api_key": secret}}
			for k, v := range ref {
				in[k] = v
			}
			return in
		}
		d.json(read, "POST", path, payload("no"), 403)
		call("POST", path, object{"credentials": []any{}}, 422)
		if invalid := call("POST", path, payload("invalid"), 422); invalid["code"] != "credential_invalid" {
			t.Fatal(invalid)
		}
		first := call("POST", path, payload("opaque-first"), 201)
		if first["active"] != true || first["name"] != "API KEY 1" {
			t.Fatal(first)
		}
		one := first["id"].(string)
		change := payload("[__HIDDEN__]")
		change["credentials"].(object)["endpoint"] = "changed"
		change["name"] = "primary"
		if update := call("PATCH", path+"/"+one, change, 200); update["name"] != "primary" || update["active"] != true {
			t.Fatal(update)
		}
		second := call("POST", path, payload("opaque-second"), 201)
		hint := second["hints"].([]any)[0].(object)
		if second["active"] != false || hint["op"] != op || hint["input"].(object)["credential_id"] != one {
			t.Fatal(second)
		}
		two := second["id"].(string)
		if got := call("POST", path+"/"+two+":activate", ref, 200); got["active"] != true || got["id"] != two {
			t.Fatal(got)
		}
		if custom {
			call("DELETE", path+"/"+one, nil, 422)
			if got := call("DELETE", path+"/"+one+"?model=other&model_type=llm", nil, 404); got["code"] != "credential_not_found" {
				t.Fatal(got)
			}
			call("DELETE", root+"/credentials/"+one, nil, 404)
		}
		call("DELETE", path+"/"+one+query, nil, 200)
		call("DELETE", path+"/"+one+query, nil, 404)
		if custom {
			model := root + "/models" + query
			if got := call("GET", root, nil, 200); got["custom_models"].([]any)[0].(object)["active_credential"].(object)["id"] != two {
				t.Fatal(got)
			}
			call("DELETE", model, nil, 200)
			if got := call("DELETE", model, nil, 404); got["code"] != "model_not_found" {
				t.Fatal(got)
			}
		}
		call("DELETE", path+"/"+two+query, nil, 200)
	}
	if restored.Load() != 2 {
		t.Fatal("masked updates did not use stored credentials", restored.Load())
	}
	var count int
	if err := db.QueryRow(t.Context(), "SELECT (SELECT count(*) FROM provider_credentials WHERE tenant_id=$1)+(SELECT count(*) FROM provider_model_credentials WHERE tenant_id=$1)", d.Tenant).Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
}
