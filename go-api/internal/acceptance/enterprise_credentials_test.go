package acceptance_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

// spec: credential-management/ee-activate-the-first-assigned-custom-model-credential
// spec: credential-management/ee-activate-the-first-assigned-provider-credential
// spec: credential-management/ee-reject-activation-using-a-credential-from-another-workspace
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

// spec: credential-management/ee-concurrent-first-activation-preserves-the-selected-credential
func TestEnterpriseFirstActivation(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.env = append(d.env, "INNER_API=true", "INNER_API_KEY=admin")
	d.start("api")
	d.Login()
	for _, tc := range []struct {
		kind, preference string
		same             bool
		status           int
	}{
		{"provider", "custom", true, 200},
		{"provider", "custom", false, 409},
		{"provider", "system", true, 409},
		{"model", "", true, 200},
		{"model", "", false, 409},
	} {
		tenant, requested := uuid.NewString(), uuid.NewString()
		selected := requested
		if !tc.same {
			selected = uuid.NewString()
		}
		target := object{"scope": tc.kind}
		credential := `INSERT INTO provider_credentials(id,tenant_id,provider_name,credential_name,encrypted_config) VALUES($1,$2,$3,$1::uuid::text,'{}')`
		binding := `INSERT INTO providers(tenant_id,provider_name,provider_type,is_valid,credential_id) VALUES($1,$2,'custom',true,$3)`
		check := `SELECT count(*),bool_and(is_valid AND credential_id=$2) FROM providers WHERE tenant_id=$1`
		if tc.kind == "model" {
			target["model"], target["model_type"] = "custom", "llm"
			credential = `INSERT INTO provider_model_credentials(id,tenant_id,provider_name,model_name,model_type,credential_name,encrypted_config) VALUES($1,$2,$3,'custom','llm',$1::uuid::text,'{}')`
			binding = `INSERT INTO provider_models(tenant_id,provider_name,model_name,model_type,is_valid,credential_id) VALUES($1,$2,'custom','llm',true,$3)`
			check = `SELECT count(*),bool_and(is_valid AND credential_id=$2) FROM provider_models WHERE tenant_id=$1`
		}
		pgtest.Exec(t, db, credential, requested, tenant, mock.Provider)
		if !tc.same {
			pgtest.Exec(t, db, credential, selected, tenant, mock.Provider)
		}
		// A concurrent writer outside Dify's workspace lock wins the insert.
		// Commit only after the API has actually blocked on the unique index.
		ready, done := make(chan struct{}), make(chan error, 1)
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		go func() {
			done <- pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
				if _, err := tx.Exec(ctx, binding, tenant, mock.Provider, selected); err != nil {
					return err
				}
				if tc.kind == "provider" {
					if _, err := tx.Exec(ctx, `INSERT INTO tenant_preferred_model_providers(id,tenant_id,provider_name,preferred_provider_type) VALUES(gen_random_uuid(),$1,$2,$3)`, tenant, mock.Provider, tc.preference); err != nil {
						return err
					}
				}
				close(ready)
				for {
					var blocked bool
					err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM pg_locks WHERE locktype='transactionid' AND NOT granted AND pg_backend_pid()=ANY(pg_blocking_pids(pid)))`).Scan(&blocked)
					if err != nil || blocked {
						return err
					}
					time.Sleep(5 * time.Millisecond)
				}
			})
		}()
		select {
		case err := <-done:
			cancel()
			t.Fatal(tc, err)
		case <-ready:
		}
		body := object{"tenant_id": tenant, "provider": "demo", "credential_id": requested, "target": target}
		resp := d.json("", "POST", "/inner/api/enterprise/model-credentials/activate", body, tc.status, map[string]string{"X-Inner-Api-Key": "admin"})
		err := <-done
		cancel()
		if err != nil {
			t.Fatal(tc, err)
		}
		if tc.status == 200 && resp["credential_id"] != requested {
			t.Fatal(tc, resp)
		}
		if tc.status == 409 && (resp["code"] != "conflict" || resp["message"] != "Another request initialized this model credential target. Retry the activation.") {
			t.Fatal(tc, resp)
		}
		var count int
		var kept bool
		if err := db.QueryRow(t.Context(), check, tenant, selected).Scan(&count, &kept); err != nil || count != 1 || !kept {
			t.Fatal(tc, count, kept, err)
		}
		if tc.kind == "provider" {
			var pref string
			if err := db.QueryRow(t.Context(), "SELECT preferred_provider_type FROM tenant_preferred_model_providers WHERE tenant_id=$1", tenant).Scan(&pref); err != nil || pref != tc.preference {
				t.Fatal(tc, pref, err)
			}
		}
	}
}
