package repo_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/app/repo"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func seedTraceCollection(t *testing.T, s *repo.Store, sc domain.Scope) (domain.TraceRunRef, string) {
	t.Helper()
	ctx := t.Context()
	app, err := s.Create(ctx, sc, domain.Metadata{Name: "Claims", Mode: "workflow"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ref := domain.TraceRunRef{Tenant: sc.Tenant, App: app, ID: uuid.NewString()}
	exec := func(query string, args ...any) { t.Helper(); pgtest.Exec(t, s.Pool, query, args...) }
	exec(`INSERT INTO application_trace_runs(id,tenant_id,app_id,source_kind,source_id,provider,config_revision,provider_config,trace_id,root_span_id,session_id,capture_content,capture_agent,state,span_count,payload_bytes,attempts,span_urls,created_at,updated_at,outer_trace,terminal_at)
 VALUES($1,$2,$3,'workflow',gen_random_uuid(),'langfuse','revision-1','{"public_key":"frozen"}','11112222333344445555666677778888','aaaaaaaaaaaaaaaa','session',false,true,'collecting',5,99,0,'{}',now(),now(),'{}',now())`, ref.ID, sc.Tenant, app)
	inv := uuid.NewString()
	exec(`INSERT INTO application_trace_invocations(id,run_id,agent_id,parent_span_id,span_id,attempt,finalized,created_at)
 VALUES($1,$2,gen_random_uuid(),'aaaaaaaaaaaaaaaa','bbbbbbbbbbbbbbbb',1,false,now())`, inv, ref.ID)
	return ref, inv
}

func TestTraceDeliveryClaims(t *testing.T) {
	s, sc := fixture(t)
	ctx := t.Context()
	ref, inv := seedTraceCollection(t, s, sc)
	exec := func(query string, args ...any) { t.Helper(); pgtest.Exec(t, s.Pool, query, args...) }
	const wait, lease = 3 * time.Minute, 2 * time.Minute
	pending := func(want int) {
		t.Helper()
		refs, err := s.PendingTraces(ctx, wait, lease, true)
		if err != nil || len(refs) != want || want == 1 && refs[0] != ref {
			t.Fatal("pending", err, refs)
		}
	}
	pending(0)
	if ok, err := s.ClaimTrace(ctx, ref, uuid.NewString(), wait, lease); err != nil || ok {
		t.Fatal("premature", ok, err)
	}
	foreign := ref
	foreign.Tenant = uuid.NewString()
	if _, err := s.ClaimTrace(ctx, foreign, uuid.NewString(), wait, lease); !errors.Is(err, domain.ErrTraceRunMissing) {
		t.Fatal(err)
	}
	exec(`INSERT INTO application_trace_batches(id,run_id,invocation_id,payload_hash,spans,final,created_at)
 VALUES(gen_random_uuid(),$1,$2,'a','[]',true,now())`, ref.ID, inv)
	exec(`UPDATE application_trace_invocations SET finalized=true WHERE id=$1`, inv)
	pending(1)
	claim := func() string {
		t.Helper()
		claims := make(chan string, 8)
		for range cap(claims) {
			go func() {
				token := uuid.NewString()
				ok, err := s.ClaimTrace(ctx, ref, token, wait, lease)
				if err != nil {
					t.Error(err)
				}
				if !ok {
					token = ""
				}
				claims <- token
			}()
		}
		winners := []string{}
		for range cap(claims) {
			if token := <-claims; token != "" {
				winners = append(winners, token)
			}
		}
		if len(winners) != 1 {
			t.Fatal("winners", len(winners))
		}
		pending(0)
		return winners[0]
	}
	token := claim()
	if err := s.SaveTraceConfig(ctx, domain.Scope{Tenant: ref.Tenant, App: ref.App, Account: sc.Account}, "langfuse", `{"public_key":"new"}`, nil, true); err != nil {
		t.Fatal(err)
	}
	for _, wrong := range []struct {
		ref   domain.TraceRunRef
		token string
	}{{ref, uuid.NewString()}, {foreign, token}} {
		if e, err := s.ClaimedTrace(ctx, wrong.ref, wrong.token); !errors.Is(err, domain.ErrTraceRunMissing) || len(e.Config) != 0 {
			t.Fatal("stale access", err)
		}
	}
	snapshot, err := s.ClaimedTrace(ctx, ref, token)
	if err != nil || snapshot.Ref != ref || snapshot.Provider != "langfuse" || string(snapshot.Config) != `{"public_key":"frozen"}` || snapshot.Session != "session" ||
		len(snapshot.Invocations) != 1 || snapshot.Invocations[0].ID != inv || !snapshot.Invocations[0].Final ||
		len(snapshot.Batches) != 1 || snapshot.Batches[0].Invocation != inv {
		t.Fatal("snapshot", err)
	}
	if ok, err := s.RenewTrace(ctx, ref, uuid.NewString()); err != nil || ok {
		t.Fatal("wrong heartbeat", err)
	}
	if ok, err := s.RenewTrace(ctx, ref, token); err != nil || !ok {
		t.Fatal("heartbeat", err)
	}
	exec(`UPDATE application_trace_runs SET export_heartbeat_at=now()-interval '5 minutes' WHERE id=$1`, ref.ID)
	pending(1)
	if refs, err := s.PendingTraces(ctx, wait, lease, false); err != nil || len(refs) != 0 {
		t.Fatal("recovery disabled", err, refs)
	}
	if ok, err := s.ClaimTrace(ctx, ref, uuid.NewString(), wait, lease); err != nil || ok {
		t.Fatal("expired", ok, err)
	}
	pending(0)
	if err = s.ReleaseTrace(ctx, ref, false); !errors.Is(err, domain.ErrTraceDuplicate) {
		t.Fatal(err)
	}
	if err = s.ReleaseTrace(ctx, ref, true); err != nil {
		t.Fatal(err)
	}
	pending(1)
	accept := domain.TraceExportResult{Outcome: domain.TraceAcknowledged, ProviderID: "remote-1", TraceURL: "https://example.com/t/1", SpanURLs: map[string]string{"span": "remote-2"}}
	if err = s.FinishTrace(ctx, ref, token, accept, 8); err != nil {
		t.Fatal(err)
	}
	token = claim()
	if err = s.FinishTrace(ctx, ref, token, domain.TraceExportResult{Outcome: domain.TraceRetryable}, 8); err != nil {
		t.Fatal(err)
	}
	pending(0)
	exec(`UPDATE application_trace_runs SET next_attempt_at=now()-interval '10 seconds' WHERE id=$1`, ref.ID)
	pending(1)
	token = claim()
	if err = s.FinishTrace(ctx, ref, token, accept, 8); err != nil {
		t.Fatal(err)
	}
	if err = s.ReleaseTrace(ctx, ref, true); !errors.Is(err, domain.ErrTraceAccepted) {
		t.Fatal(err)
	}
	if err = s.PurgeTraces(ctx, time.Now().Add(-7*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	var attempts int
	err = s.Pool.QueryRow(ctx, `SELECT attempts FROM application_trace_runs WHERE id=$1 AND export_token IS NULL AND error_code IS NULL
 AND accepted_at IS NOT NULL AND trace_url=$2 AND provider_trace_id=$3 AND span_urls->>'span'='remote-2'`, ref.ID, accept.TraceURL, accept.ProviderID).Scan(&attempts)
	if err != nil || attempts != 3 {
		t.Fatal("ack", attempts, err)
	}
	exec(`UPDATE application_trace_runs SET created_at=now()-interval '8 days' WHERE id=$1`, ref.ID)
	if err = s.PurgeTraces(ctx, time.Now().Add(-7*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	var count int
	if err = s.Pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM application_trace_runs)+(SELECT count(*) FROM application_trace_invocations)+(SELECT count(*) FROM application_trace_batches)`).Scan(&count); err != nil || count != 0 {
		t.Fatal("purge", count, err)
	}
}
