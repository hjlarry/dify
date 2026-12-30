package transport_test

import (
	"reflect"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestConsoleTraceSettings(t *testing.T) {
	f := setup(t)
	item := f.call("POST", "/agent", `{"name":"Sample"}`, 201)
	agent, app := item["id"].(string), item["app_id"].(string)
	apps, agents := "/apps/"+app, "/agent/"+agent
	defaults := map[string]any{"enabled": false, "capture_content": false, "capture_agent": true, "tracing_provider": nil}
	for _, root := range []string{apps, agents} {
		if cfg := f.call("GET", root+"/trace", "", 200); !reflect.DeepEqual(cfg, defaults) {
			t.Fatal(cfg)
		}
		f.call("GET", root+"/trace-capabilities", "", 422)
		if got := f.call("GET", root+"/trace-capabilities?tracing_provider=unknown", "", 400); got["code"] != "unsupported_tracing_provider" {
			t.Fatal(got)
		}
		for _, provider := range []string{"langfuse", "langsmith"} {
			caps := f.call("GET", root+"/trace-capabilities?tracing_provider="+provider, "", 200)
			want := map[string]any{"provider": provider, "agent_spans": true, "session": true, "native_usage": true, "native_cost": true, "span_url": true, "trace_url": true, "export_ack": "accepted", "api_collection_enabled": false}
			if !reflect.DeepEqual(caps, want) {
				t.Fatal(caps)
			}
		}
	}
	f.call("GET", "/apps/"+uuid.NewString()+"/trace-capabilities?tracing_provider=langfuse", "", 404)
	f.call("GET", "/agent/"+app+"/trace", "", 404)
	f.call("GET", "/apps/"+agent+"/trace", "", 404)
	pgtest.Exec(t, f.db, `UPDATE apps SET tracing='{"enabled":true,"tracing_provider":"langsmith","capture_content":true,"unknown":"hidden"}' WHERE id=$1`, app)
	f.auth.Config.Trace = true
	for _, root := range []string{apps, agents} {
		got := f.call("GET", root+"/trace", "", 200)
		if len(got) != 4 || got["enabled"] != true || got["tracing_provider"] != "langsmith" || got["capture_content"] != true || got["capture_agent"] != true {
			t.Fatal(got)
		}
		if f.call("GET", root+"/trace-capabilities?tracing_provider=langsmith", "", 200)["api_collection_enabled"] != true {
			t.Fatal("collection gate")
		}
	}
	pgtest.Exec(t, f.db, "UPDATE tenant_account_joins SET role='normal'")
	f.call("GET", apps+"/trace-config?tracing_provider=langfuse", "", 200)
	f.call("GET", agents+"/trace-config?tracing_provider=langfuse", "", 403)
	for _, root := range []string{apps, agents} {
		f.call("POST", root+"/trace", `{"enabled":false}`, 403)
	}
	pgtest.Exec(t, f.db, "UPDATE tenant_account_joins SET role='owner'")
	access := &rosterAccess{denied: true}
	f.auth.Enterprise = access
	f.auth.Config.RBACEnabled = true
	for _, resource := range []struct{ path, kind, id, scene string }{{apps, "app", app, "app_tracing_config"}, {agents, "agent", agent, "agent_edit"}} {
		for _, method := range []string{"GET", "POST", "PATCH", "DELETE"} {
			f.call(method, resource.path+"/trace-config", "{}", 403)
			if access.id != resource.id || access.kind != resource.kind || access.scene != resource.scene {
				t.Fatal(method, resource, access)
			}
		}
		f.call("POST", resource.path+"/trace", "{}", 403)
		if access.id != resource.id || access.kind != resource.kind || access.scene != resource.scene {
			t.Fatal(resource, access)
		}
	}
	for _, rule := range []struct{ url, kind, id, scene string }{
		{apps + "/trace", "app", app, "app_view_layout"}, {apps + "/trace-capabilities", "app", app, "app_monitor"},
		{agents + "/trace", "agent", agent, "agent_monitor"}, {agents + "/trace-capabilities", "agent", agent, "agent_monitor"},
	} {
		f.call("GET", rule.url, "", 403)
		if access.id != rule.id || access.kind != rule.kind || access.scene != rule.scene {
			t.Fatal(rule, access)
		}
	}
}
