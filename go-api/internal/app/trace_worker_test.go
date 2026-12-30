package app_test

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	apps "github.com/langgenius/dify/go-api/internal/app/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/platform/telemetry"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

type traceSink func(context.Context, string, telemetry.Destination, string, domain.TraceTree) domain.TraceExportResult

func (f traceSink) Export(ctx context.Context, name string, dest telemetry.Destination, project string, tree domain.TraceTree) domain.TraceExportResult {
	return f(ctx, name, dest, project, tree)
}

func TestTraceWorkerShutdown(t *testing.T) {
	h := shareHost(t, `{"nodes":[]}`)
	ctx, db, vault := t.Context(), h.Storage.PG, h.w.Providers.Vault
	name := "langsmith"
	const project = "https://example.com/projects/p/id"
	cfg, err := vault.Encrypt(ctx, h.Tenant, provider.Credentials{"api_key": "export-key", "endpoint": "https://frozen.example/base", "project": "old", "project_url": project}, domain.TraceSecrets(name))
	if err != nil {
		t.Fatal(err)
	}
	seed := func(config, outer string) string {
		t.Helper()
		id := uuid.NewString()
		pgtest.Exec(t, db, `INSERT INTO application_trace_runs(id,tenant_id,app_id,source_kind,source_id,provider,config_revision,provider_config,trace_id,root_span_id,session_id,capture_content,capture_agent,state,span_count,payload_bytes,attempts,span_urls,created_at,updated_at,outer_trace,terminal_at)
 VALUES($1,$2,$3,'workflow',gen_random_uuid(),'langsmith','revision-1',$4,'11112222333344445555666677778888','aaaaaaaaaaaaaaaa','session',false,true,'collecting',0,0,0,'{}',now(),now(),$5,now())`, id, h.Tenant, h.app, config, outer)
		return id
	}
	const payload = `{"trace_id":"11112222333344445555666677778888","root_span_id":"aaaaaaaaaaaaaaaa","spans":[{"id":"aaaaaaaaaaaaaaaa","parent_id":null,"name":"Run","kind":"chain","status":"ok","start_time":"2026-05-01T01:02:03Z"}]}`
	damaged := seed(cfg, "{}")
	unreadable := seed("{}", payload)
	worker := apps.TraceWorker{Vault: vault, Queue: h.svc.Apps, Lease: time.Second, Wait: time.Minute, RetentionDays: 7, MaxAttempts: 8, Parallelism: 2, Reconcile: true}
	worker.Exporter = traceSink(func(context.Context, string, telemetry.Destination, string, domain.TraceTree) domain.TraceExportResult {
		t.Error("invalid snapshot was exported")
		return domain.TraceExportResult{}
	})
	if err := worker.Poll(ctx, true); err != nil {
		t.Fatal(err)
	}
	assert := func(id, want, code string) {
		t.Helper()
		var state, failure string
		var attempts int
		err := db.QueryRow(ctx, `SELECT state,coalesce(error_code,''),attempts FROM application_trace_runs WHERE id=$1`, id).Scan(&state, &failure, &attempts)
		if err != nil || state != want || failure != code || attempts != 1 {
			t.Fatal(state, failure, attempts, err)
		}
	}
	assert(damaged, "failed", "tracing_payload_invalid")
	assert(unreadable, "failed", "tracing_config_unreadable")
	id := seed(cfg, payload)
	run, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	calls := 0
	worker.Exporter = traceSink(func(work context.Context, n string, d telemetry.Destination, url string, tree domain.TraceTree) domain.TraceExportResult {
		calls++
		if n != name || d.Endpoint != "https://frozen.example/base/otel/v1/traces" || d.Headers["x-api-key"] != "export-key" || d.Headers["Langsmith-Project"] != "old" || url != project || tree.Spans[0].Attributes["dify.tracing.run_id"] != id {
			t.Error("wrong destination or tree")
		}
		// Hold the simulated POST until the independent heartbeat has renewed
		// the lease. A second claimant must not get access.
		for work.Err() == nil {
			var renewed bool
			err := db.QueryRow(work, `SELECT export_heartbeat_at>export_started_at+interval '0.2 seconds' FROM application_trace_runs WHERE id=$1`, id).Scan(&renewed)
			if err != nil {
				t.Error(err)
				break
			}
			if renewed {
				break
			}
			select {
			case <-work.Done():
			case <-time.After(25 * time.Millisecond):
			}
		}
		if work.Err() != nil {
			t.Error("no heartbeat")
		}
		ref := domain.TraceRunRef{ID: id, App: h.app, Tenant: h.Tenant}
		if taken, err := worker.Queue.ClaimTrace(ctx, ref, uuid.NewString(), worker.Wait, worker.Lease); err != nil || taken {
			t.Error("concurrent claim", taken, err)
		}
		cancel()
		return domain.TraceExportResult{Outcome: domain.TraceAcknowledged, ProviderID: "remote"}
	})
	if err := worker.Run(run, slog.Default()); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	assert(id, "accepted", "")
	if calls != 1 {
		t.Fatal(calls)
	}
}

func TestTraceWorkerRecovery(t *testing.T) {
	h := shareHost(t, `{"nodes":[]}`)
	ctx, db, vault := t.Context(), h.Storage.PG, h.w.Providers.Vault
	cfg, err := vault.Encrypt(ctx, h.Tenant, provider.Credentials{"api_key": "a", "endpoint": "https://frozen.example/base", "project": "p", "project_url": "https://example.com/projects/p/id"}, domain.TraceSecrets("langsmith"))
	if err != nil {
		t.Fatal(err)
	}
	id := uuid.NewString
	exec := func(q string, args ...any) { t.Helper(); pgtest.Exec(t, db, q, args...) }
	seed := func(kind string) string {
		t.Helper()
		source := id()
		exec(`INSERT INTO application_trace_runs(id,tenant_id,app_id,source_kind,source_id,provider,config_revision,provider_config,trace_id,root_span_id,session_id,capture_content,capture_agent,state,span_count,payload_bytes,attempts,span_urls,created_at,updated_at)
 VALUES(gen_random_uuid(),$1,$2,$3,$4,'langsmith','v1',$5,'11112222333344445555666677778888','aaaaaaaaaaaaaaaa','session',false,false,'collecting',0,0,0,'{}',now(),now())`, h.Tenant, h.app, kind, source, cfg)
		return source
	}
	missing, workflow, node, msg, conv := seed("message"), seed("workflow"), seed("node"), seed("message"), id()
	exec(`INSERT INTO workflow_node_executions(id,tenant_id,app_id,workflow_id,triggered_from,index,node_id,node_type,title,status,created_by_role,created_by,outputs)
 VALUES($1,$2,$3,gen_random_uuid(),'single-step',1,'n','agent','Preview','paused','account',gen_random_uuid(),'{"value":"private"}')`, node, h.Tenant, h.app)
	exec(`INSERT INTO conversations(id,app_id,mode,name,inputs,status,from_source) VALUES($1,$2,'chat','C','{}','normal','api')`, conv, h.app)
	exec(`INSERT INTO messages(id,app_id,conversation_id,inputs,query,message,message_unit_price,answer,answer_unit_price,currency,from_source,status,created_at,updated_at,message_metadata)
 VALUES($1,$2,$3,'{}','prompt','[]',0,'reply',0,'USD','api','normal',now()-interval '2 min',now()-interval '1 min',
 '{"annotation_reply":null,"retriever_resources":[],"reasoning":null,"usage":{"prompt_tokens":1,"completion_tokens":2}}')`, msg, h.app, conv)
	worker := apps.TraceWorker{Vault: vault, Queue: h.svc.Apps, Lease: time.Second, Wait: time.Minute, RetentionDays: 7, MaxAttempts: 8, Parallelism: 3}
	sent := make(chan string, 8)
	worker.Exporter = traceSink(func(_ context.Context, _ string, _ telemetry.Destination, _ string, tree domain.TraceTree) domain.TraceExportResult {
		if len(tree.Spans) != 1 || tree.Spans[0].Outputs != nil {
			t.Error("unexpected captured content")
		}
		sent <- tree.Spans[0].Name
		return domain.TraceExportResult{Outcome: domain.TraceAcknowledged, ProviderID: "ok"}
	})
	assert := func(source, want, code string) {
		t.Helper()
		var got, failure string
		err := db.QueryRow(ctx, `SELECT state,coalesce(error_code,'') FROM application_trace_runs WHERE source_id=$1`, source).Scan(&got, &failure)
		if err != nil || got != want || failure != code {
			t.Fatalf("%s got (%s,%s) want (%s,%s): %v", source, got, failure, want, code, err)
		}
	}
	poll := func(full bool) {
		t.Helper()
		if err := worker.Poll(ctx, full); err != nil {
			t.Fatal(err)
		}
	}
	poll(false)
	assert(msg, "collecting", "")
	assert(missing, "collecting", "")
	poll(true)
	assert(msg, "accepted", "")
	assert(missing, "failed", "tracing_source_not_found")
	assert(node, "collecting", "")
	assert(workflow, "collecting", "")
	exec(`UPDATE workflow_node_executions SET status='succeeded' WHERE id=$1`, node)
	poll(true)
	poll(true)
	assert(node, "accepted", "")
	if len(sent) != 2 || <-sent != "message" || <-sent != "Preview" {
		t.Fatal("recovery did not emit exactly once per completed source")
	}
}
