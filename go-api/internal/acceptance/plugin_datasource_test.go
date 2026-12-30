package acceptance_test

import (
	"maps"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func (d *deployment) sourceCredential(plugin, source, name, owner, visibility, values string, preferred bool) string {
	d.T.Helper()
	id := uuid.NewString()
	pgtest.Exec(d.T, d.Storage.PG, `INSERT INTO datasource_providers(id,tenant_id,name,provider,plugin_id,auth_type,encrypted_credentials,user_id,is_default,expires_at,visibility)
 VALUES($1,$2,$3,$4,$5,'api-key',$6,nullif($7::text,'')::uuid,$8,-1,$9)`, id, d.Tenant, name, source, plugin, values, owner, preferred, visibility)
	return id
}

func TestPluginDefaultCredential(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.env = append(d.env, "INNER_API_KEY_FOR_PLUGIN=gateway-key")
	d.start("api")
	d.Login()
	const route = "datasource-credentials/default"
	const plugin = "org/source"
	payload := object{"tenant_id": d.Tenant, "plugin_id": plugin, "provider": "site"}
	d.service("", "POST", "/inner/api/"+route, payload, 404, nil)
	for field, value := range (object{"credentials": object{}, "plugin_id": "", "provider": strings.Repeat("源", 257), "tenant_id": nil}) {
		body := maps.Clone(payload)
		body[field] = value
		d.plugin(route, body, 400)
	}
	check := func(body object, id, name string, preferred bool) {
		t.Helper()
		got := d.plugin(route, body, 200)
		value, ok := got["credential"]
		if len(got) != 1 || !ok {
			t.Fatal(got)
		}
		if id == "" {
			if value != nil {
				t.Fatal(value)
			}
			return
		}
		row, ok := value.(object)
		if !ok || !maps.Equal(row, object{"id": id, "name": name, "type": "api-key", "is_default": preferred}) {
			t.Fatal(got)
		}
	}
	check(payload, "", "", false)
	const secret = `{"key":"private"}`
	d.sourceCredential(plugin, "site", "Only me", d.Account, "only_me", secret, true)
	d.sourceCredential(plugin, "site", "Partial", d.Account, "partial_members", secret, false)
	d.sourceCredential(plugin, "other", "Other", "", "only_me", secret, true)
	d.sourceCredential("org/other", "site", "Other", "", "only_me", secret, true)
	check(payload, "", "", false)
	shared := d.sourceCredential(plugin, "site", "Z", d.Account, "all_team_members", secret, false)
	first := d.sourceCredential(plugin, "site", "ßource", "", "only_me", secret, false)
	check(payload, first, "ßource", false)
	pgtest.Exec(t, db, "UPDATE datasource_providers SET is_default=(id=$1) WHERE tenant_id=$2", shared, d.Tenant)
	check(payload, shared, "Z", true)
	payload["tenant_id"] = uuid.NewString()
	check(payload, "", "", false)
}
