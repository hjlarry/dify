package acceptance_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func (d *deployment) plugin(path string, input object, status int) object {
	d.T.Helper()
	raw, _ := d.service("", "POST", "/inner/api/"+path, input, status, map[string]string{"X-Inner-Api-Key": "gateway-key"})
	var got object
	if err := json.Unmarshal(raw, &got); err != nil {
		d.T.Fatal(err)
	}
	return got
}

func TestPluginAppInfo(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.env = append(d.env, "INNER_API_KEY_FOR_PLUGIN=gateway-key")
	d.start("api")
	d.Login()
	app, _ := d.publish(childGraph)
	input := object{"tenant_id": d.Tenant, "user_id": d.Account, "user_from": "account", "app_id": app}
	const route = "fetch/app/info"
	d.service("", "POST", "/inner/api/"+route, input, 404, map[string]string{"X-Inner-Api-Key": "wrong"})
	count := func(n int) {
		t.Helper()
		var got int
		if err := db.QueryRow(t.Context(), "SELECT count(*) FROM end_users WHERE tenant_id=$1", d.Tenant).Scan(&got); err != nil || got != n {
			t.Fatal(got, n, err)
		}
	}
	count(0)
	pgtest.Exec(t, db, "UPDATE apps SET enable_api=false,enable_site=false WHERE id=$1", app)
	for range 2 {
		got := d.plugin(route, input, 200)
		fields := got["data"].(object)["data"].(object)
		form := fields["user_input_form"].([]any)
		if got["error"] != "" || len(form) != 2 || form[0].(object)["text-input"].(object)["variable"] != "left" || fields["system_parameters"] == nil {
			t.Fatal(got)
		}
	}
	count(1)
	var user string
	if err := db.QueryRow(t.Context(), "SELECT id::text FROM end_users WHERE tenant_id=$1 AND type='service-api' AND session_id=$2 AND NOT is_anonymous", d.Tenant, d.Account).Scan(&user); err != nil || user == d.Account {
		t.Fatal(err)
	}
	input["user_id"] = strings.ToUpper(user)
	d.plugin(route, input, 200)
	count(1)
	input["user_id"] = ""
	d.plugin(route, input, 200)
	input["user_id"] = "DEFAULT-USER"
	d.plugin(route, input, 200)
	count(2)
	foreign := uuid.NewString()
	pgtest.Exec(t, db, "INSERT INTO tenants(id,name) VALUES($1,'Other')", foreign)
	input["tenant_id"] = foreign
	input["user_id"] = user
	if got := d.plugin(route, input, 400); got["message"] != "app not found" {
		t.Fatal(got)
	}
	var scoped bool
	if err := db.QueryRow(t.Context(), "SELECT is_anonymous AND session_id='DEFAULT-USER' FROM end_users WHERE tenant_id=$1 AND is_anonymous", d.Tenant).Scan(&scoped); err != nil || !scoped {
		t.Fatal(err)
	}
	if err := db.QueryRow(t.Context(), "SELECT id::text<>$1 FROM end_users WHERE tenant_id=$2 AND session_id=$1", user, foreign).Scan(&scoped); err != nil || !scoped {
		t.Fatal(err)
	}
	input["tenant_id"] = d.Tenant
	input["app_id"] = d.JSON("POST", "apps", object{"name": "Unreleased", "mode": "workflow"}, 201)["id"]
	if got := d.plugin(route, input, 400); got["message"] != "unexpected app type" {
		t.Fatal(got)
	}
	delete(input, "user_id")
	d.plugin(route, input, 400)
	count(2)
}
