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
