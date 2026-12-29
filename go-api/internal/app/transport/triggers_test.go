package transport_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestConsoleTriggers(t *testing.T) {
	f := setup(t)
	f.auth.Config.TriggerURL = "https://hooks.example.test/prefix/"
	p := f.workflow("workflow")
	app := strings.TrimSuffix(p, "/workflows")
	path := p + "/triggers/webhook?node_id=hook"
	if got := f.call("GET", path, "", 404); got["code"] != "webhook_trigger_not_found" {
		t.Fatal(got)
	}
	f.call("POST", p+"/draft", `{"graph":{"nodes":[{"id":"hook","data":{"type":"trigger-webhook","title":"event","method":"GET"}},{"id":"finish","data":{"type":"end","outputs":[]}}],"edges":[{"source":"hook","target":"finish"}]},"features":{}}`, 200)
	hook := f.call("GET", path, "", 200)
	id := hook["webhook_id"].(string)
	if id == "" || hook["webhook_url"] != "https://hooks.example.test/prefix/triggers/webhook/"+id || hook["webhook_debug_url"] != "https://hooks.example.test/prefix/triggers/webhook-debug/"+id {
		t.Fatal(hook)
	}
	if _, err := time.Parse("2006-01-02T15:04:05", hook["created_at"].(string)); err != nil {
		t.Fatal(err)
	}
	list := func() []any { return f.call("GET", app+"/triggers", "", 200)["data"].([]any) }
	if len(list()) != 0 {
		t.Fatal("draft enabled an endpoint")
	}
	f.call("POST", p+"/publish", "{}", 200)
	item := list()[0].(map[string]any)
	if item["status"] != "enabled" || item["trigger_type"] != "trigger-webhook" || item["title"] != "event" || item["icon"] != "" {
		t.Fatal(item)
	}
	body := fmt.Sprintf(`{"trigger_id":%q,"enable_trigger":false}`, item["id"])
	f.call("POST", app+"/trigger-enable", `{"enable_trigger":false}`, 422)
	other := strings.TrimSuffix(f.workflow("workflow"), "/workflows")
	if got := f.call("POST", other+"/trigger-enable", body, 404); got["code"] != "app_trigger_not_found" {
		t.Fatal(got)
	}
	pgtest.Exec(t, f.db, "UPDATE tenant_account_joins SET role='normal' WHERE tenant_id=$1", f.tenant)
	f.call("POST", app+"/trigger-enable", body, 403)
	if list()[0].(map[string]any)["status"] != "enabled" {
		t.Fatal("unauthorized update")
	}
	pgtest.Exec(t, f.db, "UPDATE tenant_account_joins SET role='owner' WHERE tenant_id=$1", f.tenant)
	if got := f.call("POST", app+"/trigger-enable", body, 200); got["status"] != "disabled" {
		t.Fatal(got)
	}
	f.call("POST", p+"/publish", "{}", 200)
	if list()[0].(map[string]any)["status"] != "disabled" || f.call("GET", path, "", 200)["webhook_id"] != id {
		t.Fatal("publication changed existing trigger")
	}
	pgtest.Exec(t, f.db, `INSERT INTO agents(tenant_id,name,description,role,scope,source,app_id,backing_app_id) VALUES($1,'hidden','','','workflow_only','workflow',gen_random_uuid(),$2)`, f.tenant, strings.TrimPrefix(other, "/apps/"))
	f.call("GET", other+"/triggers", "", 404)
	f.call("POST", other+"/trigger-enable", body, 404)
	pgtest.Exec(t, f.db, "UPDATE apps SET status='disabled' WHERE id=$1", strings.TrimPrefix(app, "/apps/"))
	f.call("GET", path, "", 404)
	f.call("POST", app+"/trigger-enable", body, 404)
	f.call("GET", app+"/triggers", "", 404)
}
