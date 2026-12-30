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

func TestConsoleTraceRunSources(t *testing.T) {
	f := setup(t)
	id := uuid.NewString
	app := f.call("POST", "/apps", `{"name":"Monitor","mode":"advanced-chat"}`, 201)["id"].(string)
	agent := f.call("POST", "/agent", `{"name":"Traced"}`, 201)
	agentApp, agentID := agent["app_id"].(string), agent["id"].(string)
	workflow, run, node, trace, message, agentMsg := id(), id(), id(), id(), id(), id()
	exec := func(sql string, args ...any) { t.Helper(); pgtest.Exec(t, f.db, sql, args...) }
	exec(`INSERT INTO workflow_runs(id,tenant_id,app_id,workflow_id,type,triggered_from,version,status,created_by_role,created_by)
 VALUES($1,$2,$3,$4,'chat','app-run','one','succeeded','account',$5)`, run, f.tenant, app, workflow, f.account)
	exec(`INSERT INTO workflow_node_executions(id,tenant_id,app_id,workflow_id,workflow_run_id,triggered_from,index,node_id,node_type,title,status,created_by_role,created_by)
 VALUES($1,$2,$3,$4,$5,'workflow-run',1,'n','agent','Agent','succeeded','account',$6)`, node, f.tenant, app, workflow, run, f.account)
	exec(`INSERT INTO messages(id,app_id,conversation_id,workflow_run_id,inputs,query,message,message_unit_price,answer,answer_unit_price,currency,from_source)
 VALUES($1,$2,gen_random_uuid(),$3,'{}','Question','[]',0,'Answer',0,'USD','console'),($4,$5,gen_random_uuid(),NULL,'{}','Q','[]',0,'A',0,'USD','console')`, message, app, run, agentMsg, agentApp)
	base := "/apps/" + app + "/trace-runs/"
	roster := "/agent/" + agentID + "/trace-runs/"
	missing := f.call("GET", base+"workflow/"+run, "", 200)
	if len(missing) != 17 || missing["status"] != "not_collected" || missing["capture_agent"] != nil || missing["capabilities"] != nil {
		t.Fatal(missing)
	}
	if got := f.call("POST", base+"workflow/"+run+"/retry", "{}", 404); got["code"] != "tracing_run_not_found" {
		t.Fatal(got)
	}
	f.call("GET", base+"unknown/"+run, "", 422)
	f.call("GET", base+"workflow/"+run+"?node_execution_id=bad", "", 422)
	if f.call("GET", base+"message/"+agentMsg, "", 404)["code"] != "tracing_source_not_found" {
		t.Fatal("wrong app")
	}
	f.call("GET", roster+message, "", 404)
	add := func(trace, owner, kind, source string) {
		exec(`INSERT INTO application_trace_runs(id,tenant_id,app_id,source_kind,source_id,provider,config_revision,provider_config,trace_id,root_span_id,session_id,capture_content,capture_agent,state,span_count,payload_bytes,attempts,span_urls,created_at,updated_at,accepted_at,trace_url,provider_trace_id)
      VALUES($1,$2,$3,$4,$5,'langfuse','revision-1','{"host":"https://frozen.example","project_key":"old","public_key":"hidden","secret_key":"sensitive"}',
      '11112222333344445555666677778888','aaaaaaaaaaaaaaaa','session',false,true,'accepted',5,99,2,
      '{"bbbbbbbbbbbbbbbb":"https://frozen.example/second","aaaaaaaaaaaaaaaa":"https://frozen.example/first"}',
      now(),now(),'2026-04-02 03:04:05.253','https://frozen.example/link','external')`, trace, f.tenant, owner, kind, source)
	}
	add(trace, app, "workflow", run)
	add(id(), agentApp, "message", agentMsg)
	exec(`INSERT INTO application_trace_invocations(id,run_id,agent_id,parent_span_id,span_id,node_execution_id,attempt,finalized,created_at)
 VALUES(gen_random_uuid(),$1,$2,'1111222233334444','aaaaaaaaaaaaaaaa',$3,1,true,now()),
 (gen_random_uuid(),$1,$2,'1111222233334444','bbbbbbbbbbbbbbbb',$3,2,true,now()-interval '1s')`, trace, agentID, node)
	for _, tc := range []struct {
		path, kind, source string
		withSpan           bool
	}{
		{base + "workflow/" + run, "workflow", run, false},
		{base + "workflow/" + run + "?node_execution_id=" + node, "workflow", run, true},
		{base + "message/" + message + "?node_execution_id=" + node, "message", message, true},
		{base + "node/" + node, "node", node, true}, {roster + agentMsg, "message", agentMsg, false},
	} {
		got := f.call("GET", tc.path, "", 200)
		caps := got["capabilities"].(map[string]any)
		if len(got) != 17 || got["source_id"] != tc.source || got["source_kind"] != tc.kind || got["status"] != "accepted" ||
			got["trace_id"] != "external" || got["project_url"] != "https://frozen.example/project/old" || got["accepted_at"] != "2026-04-02T03:04:05.253000Z" ||
			got["attempts"] != float64(2) || got["capture_content"] != false || got["queryable"] != nil || len(caps) != 8 ||
			tc.withSpan && got["span_url"] != "https://frozen.example/second" || !tc.withSpan && got["span_url"] != nil {
			t.Fatal(tc, got)
		}
	}
	for _, url := range []string{"workflow/" + run, "node/" + node} {
		if f.call("GET", base+url+"?node_execution_id="+id(), "", 404)["code"] != "tracing_node_not_found" {
			t.Fatal("foreign invocation")
		}
	}
	retry := base + "workflow/" + run + "/retry"
	agentRetry := roster + agentMsg + "/retry"
	ack := `{"acknowledge_possible_duplicates":true}`
	for _, body := range []string{`{"extra":1}`, `{"acknowledge_possible_duplicates":1}`, `{"acknowledge_possible_duplicates":null}`, `{"acknowledge_possible_duplicates":"true"}`} {
		f.call("POST", retry, body, 422)
	}
	if got := f.call("POST", retry, ack, 409); got["code"] != "tracing_already_accepted" {
		t.Fatal(got)
	}
	f.call("POST", retry+"?node_execution_id="+id(), ack, 404)
	exec(`UPDATE application_trace_runs SET state='uncertain',error_code='provider_acceptance_unknown',outer_trace='{}',accepted_at=NULL,provider_trace_id=NULL,trace_url=NULL,span_urls='{}' WHERE id=$1`, trace)
	if got := f.call("POST", retry, "{}", 409); got["code"] != "tracing_duplicate_acknowledgement_required" {
		t.Fatal(got)
	}
	if got := f.call("POST", base+"message/"+message+"/retry?node_execution_id="+node, ack, 200); got["status"] != "ready" || got["error_code"] != nil || got["attempts"] != float64(2) || got["project_url"] != "https://frozen.example/project/old" {
		t.Fatal(got)
	}
	if got := f.call("POST", retry, ack, 409); got["code"] != "tracing_retry_not_allowed" {
		t.Fatal(got)
	}
	exec(`UPDATE application_trace_runs SET state='failed',error_code='provider_export_rejected',outer_trace='{}' WHERE app_id=$1`, agentApp)
	if got := f.call("POST", agentRetry, "{}", 200); got["status"] != "ready" {
		t.Fatal(got)
	}
	exec(`UPDATE workflow_node_executions SET workflow_id=gen_random_uuid() WHERE id=$1`, node)
	f.call("GET", base+"node/"+node, "", 404)
	add(id(), app, "node", node)
	if got := f.call("GET", base+"node/"+node, "", 200); got["span_url"] != nil || got["status"] != "accepted" {
		t.Fatal("direct node precedence", got)
	}
	access := &rosterAccess{denied: true}
	f.auth.Enterprise = access
	f.auth.Config.RBACEnabled = true
	f.call("GET", base+"workflow/"+run, "", 403)
	if access.scene != "app_log_and_annotation" || access.id != app {
		t.Fatal(access)
	}
	f.call("POST", retry, `{bad`, 403)
	if access.scene != "app_tracing_config" || access.id != app {
		t.Fatal(access)
	}
	f.call("POST", agentRetry, `{bad`, 403)
	if access.scene != "agent_edit" || access.id != agentID {
		t.Fatal(access)
	}
	f.call("GET", roster+agentMsg, "", 403)
	if access.scene != "agent_log_manage" || access.id != agentID {
		t.Fatal(access)
	}
}
