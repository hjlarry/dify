-- name: PendingTraceTerminals :many
SELECT r.* FROM application_trace_runs r
WHERE r.state IN ('collecting','ready','retrying') AND (r.outer_trace IS NULL OR r.outer_trace::text='null')
ORDER BY r.updated_at,r.id LIMIT 100;

-- name: SaveTraceTerminal :exec
UPDATE application_trace_runs
SET outer_trace=sqlc.narg(payload)::json,updated_at=sqlc.arg(at)::timestamp,
    terminal_at=CASE WHEN sqlc.narg(payload)::json IS NULL THEN terminal_at ELSE coalesce(terminal_at,sqlc.arg(at)::timestamp) END,
    root_span_id=coalesce(nullif(sqlc.arg(root)::text,''),root_span_id),
    state=CASE WHEN sqlc.arg(code)::text='' THEN state ELSE 'failed' END,
    error_code=CASE WHEN sqlc.arg(code)::text='' THEN error_code ELSE sqlc.arg(code)::text END
WHERE id=sqlc.arg(run)::text::uuid AND tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid
 AND state IN ('collecting','ready','retrying') AND (outer_trace IS NULL OR outer_trace::text='null')
 AND (sqlc.arg(code)::text='' OR updated_at=sqlc.arg(observed)::timestamp);

-- name: TraceMessageRecord :one
SELECT m.conversation_id::text AS conversation,c.mode AS conversation_mode,m.message_tokens,m.answer_tokens,m.model_provider,m.model_id,m.status,m.error,m.message_metadata,
 m.created_at,m.updated_at,m.provider_response_latency,m.query,m.message,m.answer,m.agent_based,m.from_source,
 m.from_end_user_id,m.from_account_id,m.workflow_run_id,
 coalesce((SELECT l.id::text FROM workflow_app_logs l WHERE l.tenant_id=a.tenant_id AND l.app_id=m.app_id
  AND l.workflow_run_id=m.workflow_run_id ORDER BY l.created_at,l.id LIMIT 1),'')::text AS app_log,
 a.mode,a.name AS app_name,t.name AS workspace_name,e.session_id AS user_session,
 i.required,i.pending,i.last_final
FROM messages m JOIN apps a ON a.id=m.app_id
JOIN tenants t ON t.id=a.tenant_id
JOIN conversations c ON c.app_id=m.app_id AND c.id=m.conversation_id
LEFT JOIN end_users e ON e.tenant_id=a.tenant_id AND e.app_id=m.app_id AND e.id=m.from_end_user_id
CROSS JOIN LATERAL (
  SELECT (count(*)>0)::boolean AS required,
   (count(*) FILTER (WHERE NOT v.finalized OR v.finalized_at IS NULL)>0)::boolean AS pending,
   max(v.finalized_at)::timestamp AS last_final
  FROM application_trace_invocations v WHERE v.run_id=sqlc.arg(run)::text::uuid AND v.agent_call_id IS NULL
) i
WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.id=sqlc.arg(app)::text::uuid AND m.id=sqlc.arg(source)::text::uuid;

-- name: TraceDisplayNames :one
SELECT t.name AS workspace_name,coalesce(a.name,'')::text AS app_name
FROM tenants t LEFT JOIN apps a ON a.tenant_id=t.id AND a.id=nullif(sqlc.arg(app)::text,'')::uuid
WHERE t.id=sqlc.arg(tenant)::text::uuid AND (sqlc.arg(app)::text='' OR a.id IS NOT NULL);

-- name: TraceEmbeddingModels :many
SELECT id::text AS dataset,coalesce(embedding_model_provider,'')::text AS provider,coalesce(embedding_model,'')::text AS model
FROM datasets WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=ANY(sqlc.arg(ids)::text[]::uuid[])
ORDER BY id;
