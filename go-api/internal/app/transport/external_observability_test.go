package transport_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/db"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/platform/telemetry"
	providers "github.com/langgenius/dify/go-api/internal/provider"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

func TestExternalMonitoring(t *testing.T) {
	f := setup(t)
	agent := externalFixture(f, "Metric", true)
	app := f.call("POST", "/agent", `{"name":"Reader"}`, 201)["app_id"].(string)
	base := "/external-agents/" + agent + "/monitoring"
	path := base + "?start=2025-03-09T06:00:00Z&end=2025-03-11T04:00:00Z&timezone=America%2FNew_York"
	empty := f.call("GET", path, "", 200)
	if len(empty["days"].([]any)) != 2 || empty["summary"].(map[string]any)["reported_tokens"] != nil {
		t.Fatal(empty)
	}
	pgtest.Exec(t, f.db, `WITH runs AS (INSERT INTO external_agent_invocations(id,tenant_id,agent_id,app_id,initiator_id,request_key,execution_key,origin,frame_id,sequence,submission_state,local_state,cancel_state,version,tracing_enabled,request_payload,runtime_snapshot,job_config,asset_snapshot,background_queries,created_at,updated_at,dispatched_at,started_at,ended_at)
 SELECT public.uuidv7(),$1,$2,$3,$4,'test-'||n,'test-'||n,CASE WHEN n=4 THEN 'workflow_debug' ELSE 'production' END,'root',0,'accepted','succeeded','none',1,false,'{}','{}','{}','{}',0,now(),now(),at,at,at+interval '1 second'*n
 FROM (VALUES(1,timestamp '2025-03-09 06:00'),(2,timestamp '2025-03-09 20:00'),(3,timestamp '2025-03-10 06:00'),(4,timestamp '2025-03-10 07:00'),(5,timestamp '2025-03-11 04:00')) facts(n,at)
 RETURNING id,request_key)
 INSERT INTO external_agent_trace_usage_summaries(tenant_id,invocation_id,total_tokens,source_path,adapter,revision,updated_at)
 SELECT $1,id,17,'fixture','fixture',1,now() FROM runs WHERE request_key='test-1'`, f.tenant, agent, app, f.account)
	doc := f.call("GET", path+"&app_id="+app, "", 200)
	sum := doc["summary"].(map[string]any)
	if sum["calls"] != float64(3) || sum["reported_tokens"] != float64(17) || sum["token_reporting_coverage"] != 1.0/3.0 || sum["average_call_duration"] != float64(2) || len(doc["apps"].([]any)) != 1 {
		t.Fatal(doc)
	}
	pgtest.Exec(t, f.db, "UPDATE tenant_account_joins SET role='normal' WHERE tenant_id=$1 AND account_id=$2", f.tenant, f.account)
	aggregate := f.call("GET", path, "", 200)
	if _, shown := aggregate["apps"]; shown || aggregate["summary"].(map[string]any)["calls"] != float64(3) {
		t.Fatal(aggregate)
	}
	f.call("GET", path+"&app_id="+app, "", 403)
	f.call("GET", base+"?start=2024-01-01&end=2026-01-01", "", 400)
	f.call("GET", base+"?start=2024-01-01&end=2024-01-02&timezone=unknown", "", 400)
}

type externalTraceVerifier struct{}

func (externalTraceVerifier) Verify(_ context.Context, name string, cfg provider.Credentials) (provider.Credentials, error) {
	if name == "langfuse" {
		cfg["project_key"] = "test-project"
	}
	return cfg, nil
}

func setupTraceDest(f *fixture) {
	f.apps.TraceVerifier = externalTraceVerifier{}
	f.auth.Config.PluginDaemonURL = "http://plugins.test"
	svc, _, err := providers.Register(nil, &db.Connections{PG: f.db, Objects: f.store.Objects}, f.auth, nil)
	if err != nil {
		f.t.Fatal(err)
	}
	f.apps.Vault = svc.Vault
}

func TestExternalTraceSettings(t *testing.T) {
	f := setup(t)
	setupTraceDest(f)
	agent := externalFixture(f, "Traced", true)
	path := "/external-agents/" + agent + "/tracing-config"
	lf := path + "/langfuse"
	if doc := f.call("GET", lf, "", 200); doc["configuration"] != nil {
		t.Fatal(doc)
	}
	f.call("GET", path+"/invalid", "", 400)
	body := `{"config":{"public_key":"test-public","secret_key":"test-sensitive"},"enabled":true,"capture_content":true,"expected_revision":0}`
	saved := f.call("PUT", lf, body, 200)
	if saved["revision"] != float64(1) || len(saved["configured_secrets"].([]any)) != 2 || strings.Contains(externalJSON(saved), "test-sensitive") {
		t.Fatal(saved)
	}
	var raw string
	if err := f.db.QueryRow(t.Context(), "SELECT encrypted_config::text FROM external_agent_tracing_configs WHERE agent_id=$1", agent).Scan(&raw); err != nil || strings.Contains(raw, "test-sensitive") {
		t.Fatal("expected ciphertext", err)
	}
	f.call("PUT", lf, body, 409)
	f.call("PUT", lf, `{"config":{},"enabled":true,"capture_content":false,"expected_revision":1}`, 200)
	f.call("PUT", path+"/langsmith", `{"config":{"api_key":"test-secret","project":"Project"},"enabled":true,"capture_content":false,"expected_revision":0}`, 200)
	list := f.call("GET", path, "", 200)
	if list["enabled_provider"] != "langsmith" || len(list["providers"].([]any)) != 2 || strings.Contains(externalJSON(list), "secret") {
		t.Fatal(list)
	}
	doc := f.call("GET", lf, "", 200)["configuration"].(map[string]any)
	if doc["enabled"] != false || doc["revision"] != float64(2) || doc["capture_content"] != false || strings.Contains(externalJSON(doc), "test-sensitive") {
		t.Fatal(doc)
	}
	f.call("DELETE", lf+"?expected_revision=1", "", 409)
	f.call("DELETE", lf+"?expected_revision=2", "", 204)
	pgtest.Exec(t, f.db, "UPDATE tenant_account_joins SET role='editor' WHERE tenant_id=$1", f.tenant)
	f.call("GET", path, "", 403)
	f.call("PUT", lf, body, 403)
}

func TestExternalTraceSteps(t *testing.T) {
	f := setup(t)
	path := externalRuntime(f, func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("A2A-Extensions"), domain.TraceabilityURI) {
			t.Error("missing trace negotiation")
		}
		w.Header().Set("Content-Type", "application/json")
		if r.Method == "GET" {
			fmt.Fprintf(w, `{"id":"ta","status":{"state":"TASK_STATE_COMPLETED"},"artifacts":[{"artifactId":"data","parts":[{"text":"result"}]},{"artifactId":"telemetry","extensions":[%q],"parts":[{"data":{"trace_id":"id","steps":[{"step_id":"a","name":"agent","start_time":"2026-01-01T00:00:00Z","end_time":"2026-01-01T00:00:01Z","status":"ok","call_type":"AGENT","total_tokens":"19"},{"step_id":"b","parent_step_id":"a","call_type":"TOOL","step_action":{"tool_invocation":{"tool_name":"sample","request":{"password":"private","url":"https://example.org/a?sig=private","raw":"private"}}}}]}}]}]}`, domain.TraceabilityURI)
			return
		}
		fmt.Fprintf(w, `{"task":{"id":"ta","status":{"state":"TASK_STATE_WORKING"},"metadata":{%q:{"trace_id":"id","steps":[{"step_id":"a","name":"agent","start_time":"2026-01-01T00:00:00Z"}]}}}}`, domain.ExternalTraceMetadata)
	})
	pgtest.Exec(t, f.db, "UPDATE external_agent_heads SET tracing_enabled=true WHERE tenant_id=$1", f.tenant)
	pgtest.Exec(t, f.db, `UPDATE external_agent_connection_revisions SET capabilities='{"traceability_supported":true}' WHERE tenant_id=$1`, f.tenant)
	id := f.call("POST", path+"/tests", startExternalBody, 202)["invocation_id"].(string)
	record := "/external-agent-invocations/" + id
	trace := record + "/trace"
	if doc := f.call("GET", trace, "", 200); doc["state"] != "collecting" {
		t.Fatal(doc)
	}
	runExternal(f)
	if doc := f.call("GET", trace, "", 200); doc["state"] != "received" || doc["received_steps"] != float64(1) {
		t.Fatal(doc)
	}
	pgtest.Exec(t, f.db, "UPDATE external_agent_commands SET next_run_at=now() WHERE invocation_id=$1", id)
	runExternal(f)
	f.call("GET", trace+"?revision=1", "", 409)
	doc := f.call("GET", trace+"?offset=0&limit=1", "", 200)
	if doc["received_steps"] != float64(2) || doc["next_offset"] != float64(1) || doc["revision"] != float64(2) {
		t.Fatal(doc)
	}
	parent := doc["steps"].([]any)[0].(map[string]any)
	if parent["duration_seconds"] != float64(1) || parent["total_tokens"] != float64(19) {
		t.Fatal(parent)
	}
	child := f.call("GET", trace+"?offset=1&revision=2", "", 200)["steps"].([]any)[0].(map[string]any)
	if parent["key"] != child["resolved_parent_key"] || child["name"] != "sample" {
		t.Fatal(parent, child)
	}
	step := trace + "/steps/" + child["key"].(string)
	raw := externalJSON(f.call("GET", step, "", 200))
	if strings.Contains(raw, "private") || !strings.Contains(raw, "[redacted]") {
		t.Fatal(raw)
	}
	result := f.call("GET", path+"/tests/"+id, "", 200)
	if result["state"] != "succeeded" || result["outputs"].(map[string]any)["text"] != "result" || result["statistics"].(map[string]any)["total_tokens"] != nil {
		t.Fatal(result)
	}
	f.call("GET", record+"/trace-deliveries", "", 200)
	pgtest.Exec(t, f.db, "UPDATE external_agent_invocations SET initiator_id=gen_random_uuid() WHERE id=$1", id)
	f.call("GET", step, "", 403)
	pgtest.Exec(t, f.db, "UPDATE external_agent_invocations SET test_expires_at=now() WHERE id=$1", id)
	f.call("GET", trace, "", 410)
}

type testExternalExporter struct {
	calls int
	tree  domain.TraceTree
}

func (e *testExternalExporter) Export(_ context.Context, _ string, _ telemetry.Destination, _ string, tree domain.TraceTree) domain.TraceExportResult {
	e.calls++
	e.tree = tree
	if e.calls == 1 {
		return domain.TraceExportResult{Outcome: domain.TraceUncertain}
	}
	return domain.TraceExportResult{Outcome: domain.TraceAcknowledged, TraceURL: "https://example.org/trace"}
}

func TestExternalTraceDelivery(t *testing.T) {
	f := setup(t)
	setupTraceDest(f)
	var sends atomic.Int32
	path := externalRuntime(f, func(w http.ResponseWriter, r *http.Request) {
		sends.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"message":{"messageId":"answer","role":"ROLE_AGENT","contextId":"ctx","parts":[{"text":"private-output"}]}}`)
	})
	exporter := &testExternalExporter{}
	f.apps.ExternalExporter = exporter
	provider := path + "/tracing-config/langfuse"
	f.call("PUT", provider, `{"config":{"public_key":"test-public","secret_key":"test-sensitive"},"enabled":true,"capture_content":false,"expected_revision":0}`, 200)
	id := f.call("POST", path+"/tests", startExternalBody, 202)["invocation_id"].(string)
	c := claimExternal(f)
	f.call("PUT", provider, `{"config":{},"enabled":true,"capture_content":true,"expected_revision":1}`, 200)
	if err := f.apps.ExecuteExternal(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	endpoint := "/external-agent-invocations/" + id + "/trace-deliveries"
	status := func() map[string]any {
		doc := f.call("GET", endpoint, "", 200)
		if len(doc["data"].([]any)) != 1 {
			t.Fatal(doc)
		}
		return doc["data"].([]any)[0].(map[string]any)
	}
	if d := status(); d["state"] != "pending" || d["config_revision"] != "1" {
		t.Fatal(d)
	}
	deliver := func() {
		if sent, err := f.apps.DeliverExternalTrace(t.Context()); err != nil || !sent {
			t.Fatal(sent, err)
		}
	}
	deliver()
	d := status()
	if d["state"] != "uncertain" || exporter.calls != 1 {
		t.Fatal(d)
	}
	raw := externalJSON(exporter.tree)
	if strings.Contains(raw, "private-output") || strings.Contains(raw, "hello") || !strings.Contains(raw, "target_content_disabled") {
		t.Fatal(raw)
	}
	retry := endpoint + "/" + d["id"].(string) + "/retry"
	f.call("POST", retry, "{}", 409)
	f.call("POST", retry, `{"acknowledge_possible_duplicates":true}`, 204)
	deliver()
	if d = status(); d["state"] != "accepted" || d["attempts"] != float64(2) || sends.Load() != 1 || exporter.calls != 2 {
		t.Fatal(d, sends.Load(), exporter.calls)
	}
	f.call("POST", retry, "{}", 409)
	id = f.call("POST", path+"/tests", strings.Replace(startExternalBody, "request-1", "request-2", 1), 202)["invocation_id"].(string)
	runExternal(f)
	deliver()
	raw = externalJSON(exporter.tree)
	if !strings.Contains(raw, "private-output") || !strings.Contains(raw, "hello") || !strings.Contains(raw, "content_included") {
		t.Fatal(raw)
	}
	pgtest.Exec(t, f.db, "UPDATE external_agent_invocations SET test_expires_at=now() WHERE id=$1", id)
	if err := f.apps.MaintainExternal(t.Context()); err != nil {
		t.Fatal(err)
	}
	var cleared bool
	if err := f.db.QueryRow(t.Context(), `SELECT d.state='stopped' AND d.trace_payload='{}' AND d.encrypted_config='{}' AND
  NOT EXISTS(SELECT FROM external_agent_trace_targets t WHERE t.invocation_id=d.invocation_id)
  FROM external_agent_trace_deliveries d WHERE d.invocation_id=$1`, id).Scan(&cleared); err != nil || !cleared {
		t.Fatal(cleared, err)
	}
}
