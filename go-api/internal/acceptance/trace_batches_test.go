package acceptance_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestTraceBatchJourney(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.env = append(d.env, "INNER_API_KEY_FOR_PLUGIN=trace-key", "OPS_AGENT_TRACE_ENABLED=true", "OPS_AGENT_TRACE_MAX_SPANS=1", "OPS_AGENT_TRACE_BATCH_MAX_BYTES=4096")
	id := uuid.NewString
	tenant, app, run, inv, batch := id(), id(), id(), id(), id()
	pgtest.Exec(t, db, `INSERT INTO tenants(id,name) VALUES($1,'Trace')`, tenant)
	pgtest.Exec(t, db, `INSERT INTO apps(id,tenant_id,name,mode,enable_site,enable_api) VALUES($1,$2,'Trace','workflow',true,true)`, app, tenant)
	// The business commit survived, but the producer died before saving the
	// outer trace. Only the persisted node and the runtime batch remain.
	source, wf, node, user := id(), id(), id(), id()
	pgtest.Exec(t, db, `INSERT INTO workflow_runs(id,tenant_id,app_id,workflow_id,type,triggered_from,version,status,created_by_role,created_by,created_at,finished_at)
 VALUES($1,$2,$3,$4,'workflow','app-run','one','succeeded','account',$5,now()-interval '30 seconds',now()-interval '15 seconds')`, source, tenant, app, wf, user)
	pgtest.Exec(t, db, `INSERT INTO workflow_node_executions(id,tenant_id,app_id,workflow_id,workflow_run_id,triggered_from,index,node_id,node_type,title,status,created_by_role,created_by,created_at,finished_at)
 VALUES($1,$2,$3,$4,$5,'workflow-run',1,'n','agent','Agent','succeeded','account',$6,now()-interval '29 seconds',now()-interval '16 seconds')`, node, tenant, app, wf, source, user)
	pgtest.Exec(t, db, `INSERT INTO application_trace_runs(id,tenant_id,app_id,source_kind,source_id,provider,config_revision,provider_config,trace_id,root_span_id,session_id,capture_content,capture_agent,state,span_count,payload_bytes,attempts,span_urls,created_at,updated_at)
 VALUES($1,$2,$3,'workflow',$4,'langsmith','v1','{}','11112222333344445555666677778888',$5,'session',false,true,'collecting',0,0,0,'{}',now(),now())`, run, tenant, app, source, domain.TraceSpanID(source))
	pgtest.Exec(t, db, `INSERT INTO application_trace_invocations(id,run_id,agent_id,parent_span_id,span_id,attempt,finalized,created_at,node_execution_id)
 VALUES($1,$2,gen_random_uuid(),$3,'bbbbbbbbbbbbbbbb',0,false,now(),$4)`, inv, run, domain.TraceSpanID(node), node)
	const path = "/inner/api/agent/tracing/batches"
	stop := d.start("api")
	call := func(body any, code int, message string) object {
		t.Helper()
		data, _ := d.service("", "POST", path, body, code, map[string]string{"X-Inner-Api-Key": "trace-key"})
		var got object
		if err := json.Unmarshal(data, &got); err != nil || message != "" && got["message"] != message {
			t.Fatal(code, err, string(data))
		}
		return got
	}
	span := object{"trace_id": "11112222333344445555666677778888", "span_id": "cccccccccccccccc", "parent_span_id": "bbbbbbbbbbbbbbbb", "name": "Generate", "start_time_ns": 123, "end_time_ns": 245, "status": "ok", "attributes": object{"gen_ai.operation.name": "chat", "gen_ai.prompt": "private"}}
	body := object{"run_id": run, "invocation_id": inv, "batch_id": batch, "spans": []object{span}, "final": true}
	d.service("", "POST", path, object{}, 404)
	d.service("", "POST", path, body, 404, map[string]string{"X-Inner-Api-Key": "wrong"})
	call(object{}, 400, "Invalid Agent trace batch")
	call(object{"name": strings.Repeat("x", 5000)}, 413, "")
	body["invocation_id"] = id()
	call(body, 404, "tracing_invocation_not_found")
	body["invocation_id"] = inv
	body["spans"] = []object{span, span}
	call(body, 413, "tracing_payload_limit")
	body["spans"] = []object{span}
	check := func() {
		t.Helper()
		got := call(body, 200, "")
		if len(got) != 3 || got["result"] != "success" || got["batch_id"] != batch || got["accepted_spans"] != float64(1) {
			t.Fatal(got)
		}
	}
	check()
	stop()
	d.start("api")
	check()
	body["final"] = false
	call(body, 409, "tracing_batch_conflict")
	body["batch_id"] = id()
	call(body, 409, "tracing_collection_closed")
	// No live credentials in the fixture. Reaching the vault after tree
	// assembly must fail deterministically and produce no external request.
	d.start("worker")
	deadline := time.Now().Add(10 * time.Second)
	for {
		var state, code, stored string
		var attempts, count int
		err := db.QueryRow(t.Context(), `SELECT r.state,coalesce(r.error_code,''),r.attempts,r.span_count,b.spans::text FROM application_trace_runs r JOIN application_trace_batches b ON b.run_id=r.id WHERE r.id=$1`, run).Scan(&state, &code, &attempts, &count, &stored)
		if err != nil || count != 1 || strings.Contains(stored, "private") {
			t.Fatal("stored trace", err, count)
		}
		if state == "failed" {
			if code != "tracing_config_unreadable" || attempts != 1 {
				t.Fatal(state, code, attempts)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("worker did not settle", state, code)
		}
		time.Sleep(40 * time.Millisecond)
	}
	body["batch_id"], body["final"] = batch, true
	check()
}
