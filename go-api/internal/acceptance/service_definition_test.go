package acceptance_test

import (
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestServiceAppDefinition(t *testing.T) {
	pg := pgtest.Open(t)
	d := isolated(t, pg, modelDaemon(t))
	d.start("api")
	d.Login()
	app, key := d.publish(graphLLM)
	tag := d.JSON("POST", "tags", object{"type": "app", "name": "Demo"}, 200)["id"].(string)
	d.JSON("POST", "tag-bindings", object{"type": "app", "target_id": app, "tag_ids": []string{tag}}, 200)
	// A stale binding from another tenant cannot supply this app's tags.
	foreign, workspace := uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, pg, "INSERT INTO tags(id,tenant_id,name,type,created_by) VALUES($1,$2,'Other','app',$3)", foreign, workspace, d.Account)
	pgtest.Exec(t, pg, "INSERT INTO tag_bindings(id,tenant_id,tag_id,target_id,created_by) VALUES(gen_random_uuid(),$1,$2,$3,$4)", workspace, foreign, app, d.Account)
	resource := d.JSON("POST", "resource-access-tokens", object{"name": "App", "resources": []object{{"id": app, "type": "app"}}}, 201)["token"].(string)
	pgtest.Exec(t, pg, "UPDATE apps SET enable_site=false WHERE id=$1", app)
	for _, token := range []string{key, resource} {
		info := d.json(token, "GET", "/v1/info", nil, 200)
		if len(info) != 5 || info["name"] != "Journey" || info["mode"] != "workflow" || info["author_name"] != "Owner" || len(info["tags"].([]any)) != 1 || info["tags"].([]any)[0] != "Demo" {
			t.Fatal(info)
		}
		site := d.json(token, "GET", "/v1/site", nil, 200)
		if len(site) != 15 || site["title"] != "Journey" || site["default_language"] != "zh-Hans" || site["icon_url"] != nil {
			t.Fatal(site)
		}
		for _, internal := range []string{"code", "app_id", "tenant_id", "prompt_public", "custom_config", "model_config"} {
			if _, ok := site[internal]; ok {
				t.Fatal("private field", internal)
			}
		}
	}
	pgtest.Exec(t, pg, "DELETE FROM sites WHERE app_id=$1", app)
	d.json(key, "GET", "/v1/site", nil, 403)
	d.json(key, "GET", "/v1/info", nil, 200)
	pgtest.Exec(t, pg, "UPDATE apps SET enable_api=false WHERE id=$1", app)
	for _, path := range []string{"/v1/info", "/v1/site"} {
		d.json("invalid", "GET", path, nil, 401)
		if x := d.json(key, "GET", path, nil, 403); x["code"] != "app_api_disabled" {
			t.Fatal(x)
		}
	}
}
