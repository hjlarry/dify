-- name: TraceSourceSettings :many
SELECT coalesce(a.tracing,'')::text AS policy,coalesce(c.tracing_provider,'')::text AS provider,c.tracing_config
FROM apps a LEFT JOIN trace_app_config c ON c.app_id=a.id
WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.id=sqlc.arg(app)::text::uuid
AND (
 (sqlc.arg(kind)::text='message' AND EXISTS (
    SELECT 1 FROM messages m WHERE m.app_id=a.id AND m.id=sqlc.arg(source)::text::uuid))
 OR (sqlc.arg(kind)::text='workflow' AND EXISTS (
    SELECT 1 FROM workflow_runs w WHERE w.tenant_id=a.tenant_id AND w.app_id=a.id AND w.id=sqlc.arg(source)::text::uuid))
 OR (sqlc.arg(kind)::text='node' AND EXISTS (
    SELECT 1 FROM workflow_node_executions n WHERE n.tenant_id=a.tenant_id AND n.app_id=a.id AND n.id=sqlc.arg(source)::text::uuid))
 OR (sqlc.arg(kind)::text IN ('node','workflow') AND EXISTS (
    SELECT 1 FROM workflows f WHERE f.tenant_id=a.tenant_id AND f.app_id=a.id AND f.id=nullif(sqlc.arg(workflow)::text,'')::uuid))
);

-- name: FrozenTrace :one
SELECT r.* FROM application_trace_runs r JOIN apps a ON a.tenant_id=r.tenant_id AND a.id=r.app_id
WHERE r.tenant_id=sqlc.arg(tenant)::text::uuid AND r.app_id=sqlc.arg(app)::text::uuid
 AND r.source_kind=sqlc.arg(kind) AND r.source_id=sqlc.arg(source)::text::uuid;

-- name: InsertTraceSnapshot :exec
INSERT INTO application_trace_runs(id,tenant_id,app_id,source_kind,source_id,provider,config_revision,provider_config,
 trace_id,root_span_id,session_id,capture_content,capture_agent,call_capture_enabled,call_capture_content,
 state,span_count,payload_bytes,attempts,span_urls,created_at,updated_at)
VALUES(sqlc.arg(run)::text::uuid,sqlc.arg(tenant)::text::uuid,sqlc.arg(app)::text::uuid,sqlc.arg(kind),
 sqlc.arg(source)::text::uuid,sqlc.arg(provider),sqlc.arg(revision),sqlc.arg(config)::json,
 sqlc.arg(trace_id),sqlc.arg(root),sqlc.arg(session_id),sqlc.arg(capture_content),sqlc.arg(capture_agent),
 sqlc.arg(calls)::boolean,sqlc.arg(call_content)::boolean,sqlc.arg(state),0,0,0,'{}',sqlc.arg(at)::timestamp,sqlc.arg(at)::timestamp)
ON CONFLICT(tenant_id,app_id,source_kind,source_id) DO NOTHING;

-- name: LockTraceSnapshot :one
SELECT r.* FROM application_trace_runs r JOIN apps a ON a.id=r.app_id AND a.tenant_id=r.tenant_id
WHERE r.tenant_id=sqlc.arg(tenant)::text::uuid AND r.id=sqlc.arg(run)::text::uuid FOR UPDATE OF r;

-- name: FrozenInvocation :one
SELECT * FROM application_trace_invocations
WHERE run_id=sqlc.arg(run)::text::uuid AND id=sqlc.arg(invocation)::text::uuid;

-- name: InsertTraceInvocation :exec
INSERT INTO application_trace_invocations(id,run_id,agent_id,parent_span_id,span_id,node_execution_id,attempt,finalized,agent_call_id,created_at)
VALUES(sqlc.arg(invocation)::text::uuid,sqlc.arg(run)::text::uuid,sqlc.arg(agent)::text::uuid,
 sqlc.arg(parent),sqlc.arg(span),nullif(sqlc.arg(node)::text,'')::uuid,sqlc.arg(attempt),false,
 nullif(sqlc.arg(agent_call)::text,'')::uuid,sqlc.arg(at)::timestamp);
