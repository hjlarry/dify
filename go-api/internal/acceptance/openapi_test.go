package acceptance_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

const openPrefix = "/openapi/v1"
const personalEndpoint = "account/personal-access-tokens"

func (d *deployment) personal(app string) (string, string) {
	resources := object{"mode": "all"}
	if app != "" {
		resources = object{"mode": "selected", "resources": []object{{"resource_type": "app", "resource_id": app}}}
	}
	created := d.JSON("POST", personalEndpoint, object{"name": "Deployment test", "expiration": "never", "workspace_scope": object{"mode": "none"}, "resource_scope": resources}, 201)
	return created["id"].(string), created["secret"].(string)
}

func TestOpenAppDiscovery(t *testing.T) {
	d := isolated(t, pgtest.Open(t), modelDaemon(t))
	stop := d.start("api")
	d.Login()
	doc, header := d.service("", "GET", openPrefix+"/_catalog", nil, 200)
	if bytes.Contains(doc, []byte(`"completion"`)) || header.Get("X-Dify-Catalog") != fmt.Sprintf("%x", sha256.Sum256(doc)) {
		t.Fatal("catalog excludes retired app types and must match its digest")
	}
	var catalog struct{ Ops map[string]json.RawMessage }
	if err := json.Unmarshal(doc, &catalog); err != nil || catalog.Ops["get.console_app"] == nil || catalog.Ops["describe.console_app"] == nil {
		t.Fatal("app operations absent", err)
	}
	app, serviceKey := d.publish(graphLLM)
	second := d.JSON("POST", "apps", object{"mode": "chat", "name": "Other"}, 201)["id"].(string)
	id, key := d.personal(app)
	_, all := d.personal("")
	path := openPrefix + "/apps"
	list := func(key, q string, total int) []any {
		t.Helper()
		out := d.json(key, "GET", path+q, nil, 200)
		if out["total"] != float64(total) {
			t.Fatalf("filter %s gave %v", q, out)
		}
		return out["data"].([]any)
	}
	d.json(serviceKey, "GET", path, nil, 401)
	d.json(key, "GET", openPrefix+"/workspaces/"+d.Tenant, nil, 403)
	d.json(key, "GET", path+"?workspace_id=", nil, 404)
	d.json(key, "GET", path+"?workspace_id="+uuid.NewString(), nil, 404)
	d.json(key, "GET", path+"?mode=completion", nil, 422)
	d.json(key, "GET", path+"?name="+strings.Repeat("a", 201), nil, 422)
	for _, q := range []string{"", "?workspace_id=" + d.Tenant, "?name=jourN", "?mode=workflow", "?mode=chat&name=" + app, "?other=1"} {
		row := list(key, q, 1)[0].(object)
		if row["id"] != app || row["mode"] != "workflow" || row["workspace_id"] != d.Tenant || row["workspace_name"] == "" || row["updated_at"] == nil {
			t.Fatal(row)
		}
	}
	list(key, "?name="+second, 0)
	list(key, "?mode=chat", 0)
	if page := d.json(key, "GET", path+"?workspace_id="+d.Tenant+"&name="+app+"&page=3", nil, 200); page["page"] != float64(1) || page["limit"] != float64(1) {
		t.Fatal(page)
	}
	if len(list(key, "?page=3&name="+app, 1)) != 0 {
		t.Fatal("unscoped ID search ignored its page")
	}
	if page := d.json(all, "GET", path+"?limit=1&workspace_id="+d.Tenant, nil, 200); page["total"] != float64(2) || page["hints"].([]any)[0].(object)["input"].(object)["workspace_id"] != d.Tenant {
		t.Fatal(page)
	}
	scoped := d.JSON("POST", "resource-access-tokens", object{"name": "Bound", "resources": []object{{"type": "app", "id": second}}}, 201)["token"].(string)
	if row := list(scoped, "", 1)[0].(object); row["id"] != second {
		t.Fatal(row)
	}
	d.json(scoped, "GET", path+"?workspace_id="+uuid.NewString(), nil, 403)
	target := path + "/" + app
	desc := d.json(key, "GET", target, nil, 200)
	info := desc["info"].(object)
	inputs := desc["input_schema"].(object)["properties"].(object)["inputs"].(object)
	if len(desc) != 4 || info["id"] != app || info["mode"] != "workflow" || info["service_api_enabled"] != true || info["updated_at"] == nil ||
		inputs["additionalProperties"] != false || len(inputs["required"].([]any)) != 0 || len(desc["hints"].([]any)) != 3 ||
		desc["parameters"].(object)["system_parameters"].(object)["file_size_limit"] == nil {
		t.Fatal(desc)
	}
	only := d.json(key, "GET", path+"/"+strings.ReplaceAll(app, "-", "")+"?fields=info&fields=parameters", nil, 200)
	if len(only) != 4 || only["parameters"] != nil || only["input_schema"] != nil || only["info"].(object)["id"] != app {
		t.Fatal(only)
	}
	bad := d.json(key, "GET", target+"?fields=secret,graph,secret&x=1", nil, 422)["details"].([]any)
	if len(bad) != 2 || bad[0].(object)["msg"] != "Value error, unknown field(s): ['graph', 'secret']" || bad[1].(object)["type"] != "extra_forbidden" {
		t.Fatal(bad)
	}
	d.json(key, "GET", path+"/bad", nil, 404)
	d.json(key, "GET", path+"/"+uuid.NewString(), nil, 404)
	d.json(key, "GET", path+"/"+second, nil, 403)
	d.json(scoped, "GET", target, nil, 403)
	chat := d.json(scoped, "GET", path+"/"+second, nil, 200)
	if len(chat["hints"].([]any)) != 0 || chat["input_schema"].(object)["properties"].(object)["query"].(object)["minLength"] != float64(1) {
		t.Fatal(chat)
	}
	stop()
	d.start("api")
	list(all, "", 2)
	list(key, "", 1)
	d.json(key, "GET", target+"?fields=input_schema", nil, 200)
	d.JSON("DELETE", personalEndpoint+"/"+id, nil, 204)
	d.json(key, "GET", path, nil, 401)
	d.json(key, "GET", target, nil, 401)
	list(all, "", 2)
	draft := d.JSON("POST", "apps", object{"name": "Only a draft", "mode": "workflow"}, 201)["id"].(string)
	unpublished := d.json(all, "GET", path+"/"+draft, nil, 200)
	if len(unpublished["input_schema"].(object)["properties"].(object)) != 0 || len(unpublished["parameters"].(object)) != 5 {
		t.Fatal(unpublished)
	}
}

// spec: openapi-auth/sign-in-for-one-workspace
func TestOpenGrantAppDiscovery(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.start("api")
	d.Login()
	other, foreign := uuid.NewString(), uuid.NewString()
	own := d.JSON("POST", "apps", object{"mode": "chat", "name": "Local"}, 201)["id"]
	pgtest.Exec(t, db, `INSERT INTO tenants(id,name) VALUES($1,'Outside')`, other)
	pgtest.Exec(t, db, `INSERT INTO tenant_account_joins(tenant_id,account_id,role) VALUES($1,$2,'normal')`, other, d.Account)
	pgtest.Exec(t, db, `INSERT INTO apps(id,tenant_id,name,mode,enable_api,enable_site) VALUES($1,$2,'Other','chat',true,true)`, foreign, other)
	token := d.openGrant("openapi:read", d.Tenant)
	path := openPrefix + "/apps"
	page := d.json(token, "GET", path, nil, 200)
	if page["total"] != float64(1) || page["data"].([]any)[0].(object)["id"] != own {
		t.Fatal(page)
	}
	for _, p := range []string{path + "/" + foreign, path + "?workspace_id=" + other} {
		b, h := d.service(token, "GET", p, nil, 403)
		if !bytes.Contains(b, []byte("workspace_not_granted")) || h.Get("WWW-Authenticate") != "" {
			t.Fatalf("%s %s %v", p, b, h)
		}
	}
}
