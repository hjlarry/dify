-- name: LockTraceIngestion :one
SELECT tenant_id::text AS tenant,app_id::text AS app,trace_id,state,capture_content,span_count,payload_bytes
FROM application_trace_runs WHERE id=sqlc.arg(run)::text::uuid FOR UPDATE;

-- name: TraceIngestionOwner :one
SELECT EXISTS(SELECT 1 FROM apps a WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid
  AND a.id=sqlc.arg(app)::text::uuid)::boolean AS owner_exists,
  i.finalized,coalesce(b.invocation_id::text,'')::text AS previous_invocation,
  coalesce(b.payload_hash,'') AS previous_digest
FROM (SELECT 1) AS source
LEFT JOIN application_trace_invocations i ON i.run_id=sqlc.arg(run)::text::uuid
  AND i.id=sqlc.arg(invocation)::text::uuid
LEFT JOIN application_trace_batches b ON b.run_id=sqlc.arg(run)::text::uuid
  AND b.id=sqlc.arg(batch)::text::uuid;

-- name: InsertTraceBatch :execrows
INSERT INTO application_trace_batches(id,run_id,invocation_id,payload_hash,spans,final,created_at)
VALUES(sqlc.arg(batch)::text::uuid,sqlc.arg(run)::text::uuid,sqlc.arg(invocation)::text::uuid,
       sqlc.arg(digest),sqlc.arg(spans),sqlc.arg(final),sqlc.arg(at)::timestamp)
ON CONFLICT (id) DO NOTHING;

-- name: FinalizeTraceInvocation :exec
UPDATE application_trace_invocations SET finalized=true,finalized_at=sqlc.arg(at)::timestamp
WHERE id=sqlc.arg(invocation)::text::uuid AND run_id=sqlc.arg(run)::text::uuid;

-- name: RecordTraceUsage :exec
UPDATE application_trace_runs
SET span_count=span_count+sqlc.arg(spans)::int,payload_bytes=payload_bytes+sqlc.arg(size)::bigint,
    updated_at=sqlc.arg(at)::timestamp WHERE id=sqlc.arg(run)::text::uuid;
