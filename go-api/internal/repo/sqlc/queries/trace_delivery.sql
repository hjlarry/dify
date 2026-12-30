-- name: LockTraceDelivery :one
SELECT state,coalesce(error_code,'') AS code,coalesce(export_token::text,'')::text AS token,
       export_started_at,export_heartbeat_at,attempts,next_attempt_at,terminal_at,
       (outer_trace IS NOT NULL AND outer_trace::text <> 'null')::boolean AS has_payload
FROM application_trace_runs
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid
  AND id=sqlc.arg(run)::text::uuid
FOR UPDATE;

-- Read children after acquiring the run lock, including the final batch of
-- any concurrent collector that committed while the claimant was blocked.
-- name: TraceCollectionState :one
SELECT EXISTS(SELECT 1 FROM apps WHERE tenant_id=sqlc.arg(tenant)::text::uuid
                  AND id=sqlc.arg(app)::text::uuid)::boolean AS owner_exists,
       (count(*)>0)::boolean AS pending,
       (count(*) FILTER (WHERE agent_call_id IS NULL)>0)::boolean AS required_pending
FROM application_trace_invocations WHERE run_id=sqlc.arg(run)::text::uuid AND NOT finalized;

-- name: SaveTraceDelivery :exec
UPDATE application_trace_runs
SET state=sqlc.arg(status)::varchar,error_code=nullif(sqlc.arg(code)::text,''),
    export_token=nullif(sqlc.arg(token)::text,'')::uuid,
    export_started_at=sqlc.narg(started)::timestamp,export_heartbeat_at=sqlc.narg(heartbeat)::timestamp,
    attempts=sqlc.arg(attempts),next_attempt_at=sqlc.narg(due)::timestamp,updated_at=sqlc.arg(at)::timestamp,
    accepted_at=CASE WHEN sqlc.arg(status)::varchar='accepted' THEN sqlc.arg(at)::timestamp ELSE accepted_at END,
    provider_trace_id=CASE WHEN sqlc.arg(status)::varchar='accepted' THEN nullif(sqlc.arg(provider_id)::text,'') ELSE provider_trace_id END,
    trace_url=CASE WHEN sqlc.arg(status)::varchar='accepted' THEN nullif(sqlc.arg(url)::text,'') ELSE trace_url END,
    span_urls=coalesce(sqlc.narg(links)::json,span_urls)
WHERE id=sqlc.arg(run)::text::uuid;

-- name: RenewTraceDelivery :execrows
UPDATE application_trace_runs SET export_heartbeat_at=sqlc.arg(at)::timestamp,updated_at=sqlc.arg(at)::timestamp
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid AND id=sqlc.arg(run)::text::uuid
  AND export_token=sqlc.arg(token)::text::uuid AND state='exporting';

-- name: PendingTraceDeliveries :many
SELECT r.tenant_id::text AS tenant,r.app_id::text AS app,r.id::text AS run
FROM application_trace_runs r
WHERE (sqlc.arg(reconcile)::boolean AND r.state='exporting' AND coalesce(r.export_heartbeat_at,r.export_started_at)<sqlc.arg(expired)::timestamp)
   OR (r.state IN ('collecting','ready','retrying')
       AND (r.next_attempt_at IS NULL OR r.next_attempt_at<=sqlc.arg(at)::timestamp)
       AND r.outer_trace IS NOT NULL AND r.outer_trace::text<>'null'
       AND ((sqlc.arg(reconcile)::boolean AND r.terminal_at<sqlc.arg(timeout)::timestamp) OR NOT EXISTS (
           SELECT 1 FROM application_trace_invocations i WHERE i.run_id=r.id AND NOT i.finalized)))
ORDER BY r.terminal_at IS NULL,r.updated_at,r.id LIMIT 100;

-- name: ExpiredTraceDeliveries :many
SELECT id::text AS run FROM application_trace_runs WHERE created_at<sqlc.arg(cutoff)::timestamp
ORDER BY created_at,id LIMIT 100 FOR UPDATE SKIP LOCKED;

-- name: PurgeTraceBatches :exec
DELETE FROM application_trace_batches WHERE run_id=ANY(sqlc.arg(ids)::text[]::uuid[]);

-- name: PurgeTraceInvocations :exec
DELETE FROM application_trace_invocations WHERE run_id=ANY(sqlc.arg(ids)::text[]::uuid[]);

-- name: PurgeTraceRuns :exec
DELETE FROM application_trace_runs WHERE id=ANY(sqlc.arg(ids)::text[]::uuid[]);

-- name: ClaimedTrace :one
SELECT provider,provider_config,trace_id,session_id,source_id::text AS source,
       capture_content,outer_trace
FROM application_trace_runs
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid
  AND id=sqlc.arg(run)::text::uuid AND state='exporting' AND export_token=sqlc.arg(token)::text::uuid;

-- name: TraceInvocations :many
SELECT id::text AS invocation,agent_id::text AS agent,parent_span_id,span_id,
       coalesce(node_execution_id::text,'')::text AS node,
       coalesce(agent_call_id::text,'')::text AS agent_call,attempt,finalized
FROM application_trace_invocations WHERE run_id=sqlc.arg(run)::text::uuid
ORDER BY attempt,created_at,id;

-- name: TraceBatches :many
SELECT invocation_id::text AS invocation,spans
FROM application_trace_batches WHERE run_id=sqlc.arg(run)::text::uuid
ORDER BY created_at,id;
