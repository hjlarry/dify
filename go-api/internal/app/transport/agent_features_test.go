package transport_test

import (
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestAgentFeatures(t *testing.T) {
	f := setup(t)
	item := f.call("POST", "/agent", `{"name":"Features"}`, 201)
	agent, app := item["id"].(string), item["app_id"].(string)
	path := "/agent/" + agent + "/features"
	save := func(body string) string {
		t.Helper()
		if res := f.call("POST", path, body, 200); res["result"] != "success" {
			t.Fatal(res)
		}
		var id string
		if err := f.db.QueryRow(t.Context(), `SELECT app_model_config_id::text FROM apps WHERE id=$1 AND updated_by=$2`, app, f.account).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	id := save(`{"opening_statement":"你好","suggested_questions":["开始"],"retriever_resource":{"enabled":true},
 "suggested_questions_after_answer":{"enabled":true,"prompt":"继续","model":{"name":"demo","provider":"example"}},
 "sensitive_word_avoidance":{"enabled":true,"type":"keywords","config":{"keywords":"ban","inputs_config":{"enabled":true,"preset_response":"stop"},"outputs_config":{"enabled":false}}},
 "model":{"name":"not a composer"},"file_upload":{"enabled":true}}`)
	var valid bool
	if err := f.db.QueryRow(t.Context(), `SELECT opening_statement='你好' AND suggested_questions::jsonb->>0='开始'
 AND retriever_resource::jsonb->>'enabled'='true' AND suggested_questions_after_answer::jsonb#>>'{model,name}'='demo'
 AND sensitive_word_avoidance::jsonb#>>'{config,keywords}'='ban' AND model IS NULL AND file_upload IS NULL
 FROM app_model_configs WHERE id=$1 AND app_id=$2 AND created_by=$3`, id, app, f.account).Scan(&valid); err != nil || !valid {
		t.Fatal(err, valid)
	}
	for _, raw := range []string{
		`{"suggested_questions":[null]}`,
		`{"suggested_questions_after_answer":{"enabled":true,"model":{"name":"model"}}}`,
		`{"suggested_questions_after_answer":{"prompt":"` + strings.Repeat("界", 1001) + `"}}`,
		`{"sensitive_word_avoidance":{"enabled":true,"type":"keywords","config":{"keywords":"x"}}}`,
	} {
		f.call("POST", path, raw, 422)
	}
	var still string
	if err := f.db.QueryRow(t.Context(), "SELECT app_model_config_id::text FROM apps WHERE id=$1", app).Scan(&still); err != nil || still != id {
		t.Fatal(still, err)
	}
	after := save(`{"opening_statement":null}`)
	if err := f.db.QueryRow(t.Context(), `SELECT opening_statement='' AND suggested_questions::jsonb='[]'::jsonb
 AND suggested_questions_after_answer::jsonb='{"enabled":false}'::jsonb AND retriever_resource::jsonb='{"enabled":false}'::jsonb
 AND EXISTS(SELECT 1 FROM app_model_configs WHERE id=$2 AND opening_statement='你好') FROM app_model_configs WHERE id=$1`, after, id).Scan(&valid); err != nil || !valid || id == after {
		t.Fatal(err, valid)
	}
	f.call("POST", "/agent/"+uuid.NewString()+"/features", "{}", 404)
	access := &rosterAccess{denied: true}
	f.auth.Enterprise = access
	f.auth.Config.RBACEnabled = true
	f.call("POST", path, "{}", 403)
	if access.kind != "agent" || access.scene != "agent_edit" || access.id != agent {
		t.Fatal(access)
	}
}
