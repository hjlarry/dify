package repo

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

// The run is the serialization point shared with export, retention and
// manual release. A response means the receipt and both counters committed.
func (s *Store) IngestTrace(ctx context.Context, b domain.AgentTraceBatch, maxSpans, maxBytes int) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		row, err := q.LockTraceIngestion(ctx, b.Run)
		if err != nil {
			return missing(err, domain.TraceBatchMissing)
		}
		owner, err := q.TraceIngestionOwner(ctx, sqlc.TraceIngestionOwnerParams{
			Tenant: row.Tenant, App: row.App, Run: b.Run, Invocation: b.Invocation, Batch: b.ID,
		})
		if err != nil {
			return err
		}
		if !owner.OwnerExists {
			return domain.TraceOwnerMissing
		}
		if owner.Finalized == nil {
			return domain.TraceInvocationMissing
		}
		state := domain.TraceBatchState{
			TraceID: row.TraceID, State: row.State, Final: *owner.Finalized, SpanCount: row.SpanCount, Bytes: row.PayloadBytes,
			PreviousInvocation: owner.PreviousInvocation, PreviousDigest: owner.PreviousDigest,
		}
		fresh, err := state.Admit(b, maxSpans, maxBytes)
		if err != nil || !fresh {
			return err
		}
		spans, err := json.Marshal(b.StoredSpans(row.CaptureContent))
		if err != nil {
			return err
		}
		now := traceTime(time.Now())
		n, err := q.InsertTraceBatch(ctx, sqlc.InsertTraceBatchParams{
			Batch: b.ID, Run: b.Run, Invocation: b.Invocation, Digest: b.Digest, Spans: spans, Final: b.Final, At: now,
		})
		if err != nil {
			return err
		}
		if n != 1 {
			return domain.TraceBatchConflict
		}
		if b.Final {
			if err = q.FinalizeTraceInvocation(ctx, sqlc.FinalizeTraceInvocationParams{Run: b.Run, Invocation: b.Invocation, At: now}); err != nil {
				return err
			}
		}
		return q.RecordTraceUsage(ctx, sqlc.RecordTraceUsageParams{Run: b.Run, Spans: int32(len(b.Spans)), Size: b.Bytes, At: now})
	})
}
