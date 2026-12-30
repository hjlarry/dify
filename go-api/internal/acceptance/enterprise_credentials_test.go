package acceptance_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

func TestEnterpriseCredentialsJourney(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.env = append(d.env, "INNER_API=true", "INNER_API_KEY=admin", "INNER_API_KEY_FOR_PLUGIN=plugin")
	d.start("api")
	d.Login()
	token := d.settingsToken()
	root := openPrefix + "/workspaces/" + d.Tenant + "/model-providers/" + mock.Provider
	const activate = "/inner/api/enterprise/model-credentials/activate"
	post := func(path string, payload object, status int) object {
		t.Helper()
		b, _ := d.service("", "POST", path, payload, status, map[string]string{"X-Inner-Api-Key": "admin"})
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
}
