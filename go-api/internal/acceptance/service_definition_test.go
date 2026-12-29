package acceptance_test

import (
	"bytes"
	"strings"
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
	pgtest.Exec(t, pg, `UPDATE workflows SET graph='{"nodes":[{"id":"1","data":{"type":"start","variables":[{"type":"paragraph","variable":"q","label":"Question","required":true}]}},
 {"id":"2","data":{"type":"tool","tool_name":"search","provider_id":"org/plugin/search","provider_type":"builtin","credential_id":"PRIVATE"}}]}',
 features='{"opening_statement":"Published","speech_to_text":{"enabled":true},"show_thoughts":{"enabled":true},"internal":"PRIVATE"}'
 WHERE id=(SELECT workflow_id FROM apps WHERE id=$1)`, app)
	pgtest.Exec(t, pg, `UPDATE workflows SET features='{"opening_statement":"PRIVATE"}' WHERE app_id=$1 AND version='draft'`, app)
	for _, token := range []string{key, resource} {
		p := d.json(token, "GET", "/v1/parameters", nil, 200)
		if len(p) != 12 || p["opening_statement"] != "Published" || p["speech_to_text"].(object)["enabled"] != false || p["system_parameters"].(object)["file_size_limit"] != float64(15) || p["user_input_form"].([]any)[0].(object)["paragraph"].(object)["variable"] != "q" {
			t.Fatal(p)
		}
		if _, ok := p["internal"]; ok {
			t.Fatal("returned private workflow features")
		}
		icons, h := d.service(token, "GET", "/v1/meta", nil, 200)
		if !strings.Contains(string(icons), "/console/api/workspaces/current/tool-provider/builtin/org/plugin/search/icon") || bytes.Contains(icons, []byte("PRIVATE")) {
			t.Fatal(string(icons), h)
		}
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
	pgtest.Exec(t, pg, "UPDATE apps SET workflow_id=NULL WHERE id=$1", app)
	if e := d.json(key, "GET", "/v1/parameters", nil, 400); e["code"] != "app_unavailable" {
		t.Fatal(e)
	}
	if m := d.json(key, "GET", "/v1/meta", nil, 200); len(m["tool_icons"].(object)) != 0 {
		t.Fatal(m)
	}
	model := uuid.NewString()
	pgtest.Exec(t, pg, `INSERT INTO app_model_configs(id,app_id,opening_statement,pre_prompt,user_input_form,text_to_speech,agent_mode)
 VALUES($1,$2,'Legacy','PRIVATE','[{"number":{"variable":"n","required":true}}]','{"enabled":true,"voice":"voice"}','{"tools":[{"provider_type":"api","provider_id":"gone","tool_name":"quick","credential":"PRIVATE"}]}')`, model, app)
	pgtest.Exec(t, pg, "UPDATE apps SET mode='chat',app_model_config_id=$2 WHERE id=$1", app, model)
	p := d.json(key, "GET", "/v1/parameters", nil, 200)
	if p["opening_statement"] != "Legacy" || p["user_input_form"].([]any)[0].(object)["number"].(object)["variable"] != "n" || p["text_to_speech"].(object)["enabled"] != false || p["text_to_speech"].(object)["voice"] != nil || p["pre_prompt"] != nil {
		t.Fatal(p)
	}
	meta := d.json(key, "GET", "/v1/meta", nil, 200)
	if meta["tool_icons"].(object)["quick"].(object)["content"] != "😁" {
		t.Fatal(meta)
	}
	pgtest.Exec(t, pg, "UPDATE apps SET enable_api=false WHERE id=$1", app)
	for _, path := range []string{"/v1/info", "/v1/site", "/v1/parameters", "/v1/meta"} {
		d.json("invalid", "GET", path, nil, 401)
		if x := d.json(key, "GET", path, nil, 403); x["code"] != "app_api_disabled" {
			t.Fatal(x)
		}
	}
}
