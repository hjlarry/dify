package acceptance_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

func TestEnterpriseCredentialsJourney(t *testing.T) {
	db := pgtest.Open(t)
	var modelReads atomic.Int32
	daemon := mock.New(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		if c.Path == "management/tool" {
			decl := object{"identity": object{"name": "demo"}, "credentials_schema": []object{{"name": "api_key", "type": "secret-input"}, {"name": "endpoint", "type": "text-input"}}}
			mock.Reply(w, object{"tenant_id": c.Tenant, "provider": "demo", "plugin_id": "langgenius/demo", "plugin_unique_identifier": mock.Identifier, "declaration": decl})
			return
		}
		if c.Path == "management/models" {
			modelReads.Add(1)
		}
		if !mock.Model(w, c) {
			t.Error(c.Path)
			http.NotFound(w, r)
		}
	})
	d := isolated(t, db, daemon)
	d.env = append(d.env, "INNER_API=true", "INNER_API_KEY=admin", "INNER_API_KEY_FOR_PLUGIN=plugin")
	stop := d.start("api")
	d.Login()
	token := d.settingsToken()
	root := openPrefix + "/workspaces/" + d.Tenant + "/model-providers/" + mock.Provider
	const resolve = "/inner/api/enterprise/credentials/resolve"
	const activate = "/inner/api/enterprise/model-credentials/activate"
	post := func(path string, payload object, status int) object {
		t.Helper()
		b, headers := d.service("", "POST", path, payload, status, map[string]string{"X-Inner-Api-Key": "admin"})
		if path == resolve && status == 200 && headers.Get("Cache-Control") != "no-store" {
			t.Fatal("cacheable credential result")
		}
		if (path == activate || status != 200) && strings.Contains(string(b), "opaque-") {
			t.Fatal("unexpected sensitive output")
		}
		var out object
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	d.service("", "POST", activate, object{}, 401, map[string]string{"X-Inner-Api-Key": "plugin"})
	if got := post(activate, object{}, 422); got["code"] != "unprocessable_entity" || !strings.Contains(got["message"].(string), "tenant_id") {
		t.Fatal(got)
	}
	newKey := func(custom bool, label string) string {
		t.Helper()
		path := root + "/credentials"
		payload := object{"credentials": object{"api_key": "opaque-" + label, "endpoint": "test"}}
		if custom {
			path = root + "/models/credentials"
			payload["model"] = "custom"
			payload["model_type"] = "llm"
		}
		return d.json(token, "POST", path, payload, 201)["id"].(string)
	}
	provider := newKey(false, "provider")
	model := newKey(true, "model")
	pgtest.Exec(t, db, "DELETE FROM providers WHERE tenant_id=$1", d.Tenant)
	pgtest.Exec(t, db, "DELETE FROM provider_models WHERE tenant_id=$1", d.Tenant)
	request := object{"tenant_id": d.Tenant, "provider": "demo", "credential_id": provider}
	for _, target := range []any{nil, object{}, object{"scope": "unknown"}, object{"scope": "model", "model_type": "foo"}, object{"scope": "provider", "model": "extra"}} {
		request["target"] = target
		post(activate, request, 422)
	}
	request["target"] = object{"scope": "provider"}
	request["extra"] = "opaque-extra"
	post(activate, request, 422)
	delete(request, "extra")
	request["tenant_id"] = uuid.NewString()
	post(activate, request, 404)
	request["tenant_id"] = d.Tenant
	if got := post(activate, request, 200); got["credential_id"] != provider || len(got) != 1 {
		t.Fatal(got)
	}
	request["target"] = object{"scope": "model", "model_type": "llm", "model": "custom"}
	post(activate, request, 404)
	request["credential_id"] = model
	if got := post(activate, request, 200); got["credential_id"] != model || len(got) != 1 {
		t.Fatal(got)
	}
	var bound bool
	if err := db.QueryRow(t.Context(), `SELECT EXISTS(SELECT FROM providers WHERE tenant_id=$1 AND is_valid AND credential_id=$2)
 AND EXISTS(SELECT FROM provider_models WHERE tenant_id=$1 AND is_valid AND credential_id=$3 AND model_name='custom' AND model_type='llm')`, d.Tenant, provider, model).Scan(&bound); err != nil || !bound {
		t.Fatal("missing activation", err)
	}
	tool := uuid.NewString()
	pgtest.Exec(t, db, `INSERT INTO tool_builtin_providers(id,tenant_id,user_id,provider,credential_type,encrypted_credentials)
 SELECT $1,tenant_id,$2,$3,'api-key',encrypted_config FROM provider_credentials WHERE id=$4`, tool, d.Account, mock.Provider, provider)
	stop()
	d.start("api")
	d.service("", "POST", resolve, object{}, 401, map[string]string{"X-Inner-Api-Key": "plugin"})
	if got := post(resolve, object{"tenant_id": d.Tenant}, 200); len(got["credentials"].([]any)) != 0 {
		t.Fatal("missing empty batch")
	}
	batch := func(status int, items ...object) object {
		t.Helper()
		return post(resolve, object{"tenant_id": d.Tenant, "credentials": items}, status)
	}
	ref := object{"provider": mock.Provider, "kind": "model", "credential_id": provider}
	builtin := object{"provider": mock.Provider, "kind": "tool", "credential_id": tool}
	start := modelReads.Load()
	values := batch(200, builtin)["credentials"].([]any)
	if len(values) != 1 || start != modelReads.Load() {
		t.Fatal("model catalog loaded for tool-only call")
	}
	values = batch(200, builtin, ref, ref)["credentials"].([]any)
	if len(values) != 3 || modelReads.Load()-start != 1 {
		t.Fatal("expected exactly one model catalog lookup")
	}
	for i, v := range values {
		item := v.(map[string]any)
		if i == 0 && item["credential_id"] != tool || i > 0 && item["credential_id"] != provider {
			t.Fatal("credential order changed")
		}
		data := item["values"].(map[string]any)
		if data["api_key"] != "opaque-provider" || data["endpoint"] != "test" {
			t.Fatal("wrong runtime form")
		}
	}
	batch(422, object{"kind": "tool", "extra": "opaque-extra"})
	batch(400, ref, object{"kind": "unknown", "provider": mock.Provider, "credential_id": tool})
	batch(404, builtin, object{"provider": mock.Provider, "kind": "model", "credential_id": model})
	batch(404, ref, object{"provider": mock.Provider, "kind": "tool", "credential_id": provider})
	post(resolve, object{"tenant_id": uuid.NewString(), "credentials": []object{ref}}, 404)
	pgtest.Exec(t, db, "UPDATE provider_credentials SET encrypted_config='[]' WHERE id=$1", provider)
	if got := batch(400, builtin, ref); len(got) != 1 || !strings.HasSuffix(got["message"].(string), "has invalid config") {
		t.Fatal("unexpected invalid config result")
	}
	pgtest.Exec(t, db, `UPDATE provider_credentials SET encrypted_config='{"api_key":"opaque-invalid"}' WHERE id=$1`, provider)
	if got := batch(400, builtin, ref); len(got) != 1 || !strings.HasSuffix(got["message"].(string), "decrypt failed") {
		t.Fatal("unexpected decryption failure result")
	}
}
