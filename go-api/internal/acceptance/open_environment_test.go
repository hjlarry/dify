package acceptance_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestOpenEnvironment(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.start("api")
	d.Login()
	token := d.settingsToken()
	app := d.JSON("POST", "apps", object{"name": "Variables", "mode": "workflow"}, 201)["id"].(string)
	path := openPrefix + "/apps/" + app + "/env"
	if err := d.json(token, "GET", path, nil, 404); err["code"] != "draft_not_found" {
		t.Fatal(err)
	}
	d.JSON("POST", "apps/"+app+"/workflows/draft", object{"graph": json.RawMessage(graphLLM), "features": object{}}, 200)
	_, resource := d.personal(app)
	d.json(resource, "GET", path, nil, 403)
	d.json(d.appResourceKey(app), "GET", path, nil, 403)
	read := d.openGrant("openapi:read", d.Tenant)
	d.json(read, "GET", path, nil, 200)
	d.json(read, "PUT", path+"/secret", object{}, 403)
	put := func(id, name, typ string, value any, status int) object {
		t.Helper()
		return d.json(token, "PUT", path+"/"+id, object{"name": name, "value_type": typ, "value": value}, status)
	}
	const mask = "********************"
	if got := put("secret", "KEY", "secret", mask, 400); got["code"] != "secret_mask_unknown_id" {
		t.Fatal(got)
	}
	if got := put("secret", "KEY", "string", mask, 400); got["code"] != "secret_mask_not_secret" {
		t.Fatal(got)
	}
	d.json(token, "PUT", path+"/extra", object{"value_type": "object", "value": 1, "name": "BAD", "description": nil, "extra": true}, 422)
	if got := put("number", "COUNT", "number", nil, 400); got["code"] != "bad_request" {
		t.Fatal(got)
	}
	put("number", "COUNT", "number", true, 200)
	if row := d.json(token, "GET", path, nil, 200)["data"].([]any)[0].(object); row["value"] != float64(1) {
		t.Fatal(row)
	}
	put("number", "COUNT", "number", 3.5, 200)
	if got := put("number", "COUNT", "string", "[__HIDDEN__]", 400); got["code"] != "secret_mask_unknown_id" {
		t.Fatal(got)
	}
	put("other", "COUNT", "number", 5, 400)
	put("secret", "KEY", "secret", "unreported-value", 200)
	put("blank", "EMPTY", "secret", "", 200)
	cipher := func(name string) string {
		t.Helper()
		var stored string
		if err := db.QueryRow(t.Context(), `SELECT environment_variables::jsonb->$2->>'value' FROM workflows WHERE app_id=$1 AND version='draft'`, app, name).Scan(&stored); err != nil {
			t.Fatal(err)
		}
		return stored
	}
	before := cipher("KEY")
	put("secret", "KEY", "string", "[__HIDDEN__]", 200)
	if before == "" || strings.Contains(before, "unreported-value") {
		t.Fatal("plaintext in storage")
	}
	d.json(token, "PUT", path+"/secret", object{"name": "RENAMED", "value_type": "secret", "value": mask, "description": "renamed"}, 200)
	if before != cipher("RENAMED") {
		t.Fatal("lost the original secret on rename")
	}
	rows := d.json(read, "GET", path, nil, 200)["data"].([]any)
	if len(rows) != 3 {
		t.Fatal("incorrect number of draft variables")
	}
	count, key, empty := rows[0].(object), rows[1].(object), rows[2].(object)
	if len(key) != 5 || key["name"] != "RENAMED" || key["id"] != "secret" || key["description"] != "renamed" || key["value"] != mask || empty["value"] != "" || count["value"] != 3.5 || count["value_type"] != "number" {
		t.Fatal("variable shape, value or masking changed")
	}
	if got := d.json(token, "DELETE", path+"/unknown", nil, 404); got["code"] != "env_variable_not_found" {
		t.Fatal(got)
	}
	// Race two deletes through the public API. Only one observes the row
	// inside the transaction that writes the new draft.
	statuses := make(chan int, 2)
	for range 2 {
		req, err := http.NewRequestWithContext(t.Context(), "DELETE", d.URL+path+"/secret", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		go func() {
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				statuses <- 0
				return
			}
			_ = resp.Body.Close()
			statuses <- resp.StatusCode
		}()
	}
	a, b := <-statuses, <-statuses
	if (a != 404 || b != 200) && (a != 200 || b != 404) {
		t.Fatalf("delete statuses %d,%d", a, b)
	}
	if rows := d.json(read, "GET", path, nil, 200)["data"].([]any); len(rows) != 2 {
		t.Fatal("delete changed unrelated variables")
	}
	pgtest.Exec(t, db, "UPDATE apps SET enable_api=false WHERE id=$1", app)
	if got := d.json(token, "GET", path, nil, 403); got["code"] != "service_api_disabled" {
		t.Fatal(got)
	}
	pgtest.Exec(t, db, "UPDATE apps SET enable_api=true,mode='advanced-chat' WHERE id=$1", app)
	d.json(token, "GET", path, nil, 200)
	pgtest.Exec(t, db, "UPDATE tenant_account_joins SET role='normal' WHERE account_id=$1", d.Account)
	d.json(token, "GET", path, nil, 403)
	d.json(token, "DELETE", path+"/blank", nil, 403)
}
