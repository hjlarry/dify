package repo_test

import (
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestTraceBatchTransaction(t *testing.T) {
	ctx := t.Context()
	s, sc := fixture(t)
	ref, inv := seedTraceCollection(t, s, sc)
	id := uuid.NewString()
	batch := func(run, invocation, trace string) domain.AgentTraceBatch {
		t.Helper()
		b, err := domain.ParseTraceBatch(map[string]any{
			"run_id": run, "invocation_id": invocation, "batch_id": id, "final": true,
			"spans": []any{map[string]any{
				"span_id": "cccccccccccccccc", "trace_id": trace, "parent_span_id": "bbbbbbbbbbbbbbbb", "name": "model",
				"status": "error", "status_message": "private", "start_time_ns": 1, "end_time_ns": 2,
				"attributes": map[string]any{"gen_ai.prompt": "private", "gen_ai.usage.input_tokens": 42},
			}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	const trace = "11112222333344445555666677778888"
	b := batch(ref.ID, inv, trace)
	put := func(want error, v domain.AgentTraceBatch) {
		t.Helper()
		if err := s.IngestTrace(ctx, v, 6, 99+int(b.Bytes)); !errors.Is(err, want) {
			t.Fatal("batch", err, want)
		}
	}
	put(domain.TraceBatchMissing, batch(uuid.NewString(), inv, trace))
	put(domain.TraceInvocationMissing, batch(ref.ID, uuid.NewString(), trace))
	put(domain.TraceIDMismatch, batch(ref.ID, inv, strings.Repeat("1", 32)))
	if err := s.IngestTrace(ctx, b, 5, 10000); err != domain.TracePayloadLimit {
		t.Fatal(err)
	}
	if err := s.IngestTrace(ctx, b, 6, 99); err != domain.TracePayloadLimit {
		t.Fatal(err)
	}

	// Force the last write to fail. Receipt and invocation must roll back.
	pgtest.Exec(t, s.Pool, `ALTER TABLE application_trace_runs ADD CONSTRAINT test_guard CHECK (span_count<=5)`)
	if err := s.IngestTrace(ctx, b, 7, 10000); err == nil {
		t.Fatal("guard did not fire")
	}
	pgtest.Exec(t, s.Pool, `ALTER TABLE application_trace_runs DROP CONSTRAINT test_guard`)
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			if err := s.IngestTrace(ctx, b, 6, 99+int(b.Bytes)); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	var raw string
	var size int64
	var count int32
	var final bool
	err := s.Pool.QueryRow(ctx, `SELECT r.span_count,r.payload_bytes,i.finalized AND i.finalized_at IS NOT NULL,b.spans::text
 FROM application_trace_runs r JOIN application_trace_invocations i ON r.id=i.run_id
 JOIN application_trace_batches b ON i.id=b.invocation_id WHERE b.id=$1`, id).Scan(&count, &size, &final, &raw)
	if err != nil || count != 6 || size != 99+b.Bytes || !final || strings.Contains(raw, "private") || !strings.Contains(raw, "gen_ai.usage.input_tokens") {
		t.Fatal(count, size, final, err)
	}
	pgtest.Exec(t, s.Pool, `UPDATE application_trace_runs SET state='accepted' WHERE id=$1`, ref.ID)
	put(nil, b)
	put(domain.TraceBatchConflict, batch(ref.ID, inv, strings.Repeat("1", 32)))
	other, second := seedTraceCollection(t, s, sc)
	put(domain.TraceBatchConflict, batch(other.ID, second, trace))
	id = uuid.NewString()
	put(domain.TraceCollectionClosed, batch(ref.ID, inv, trace))
	pgtest.Exec(t, s.Pool, `UPDATE application_trace_runs SET app_id=gen_random_uuid() WHERE id=$1`, other.ID)
	put(domain.TraceOwnerMissing, batch(other.ID, second, trace))
}
