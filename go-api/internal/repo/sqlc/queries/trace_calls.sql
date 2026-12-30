-- name: TraceCallScope :one
-- Capture once, before exposing the parent capability to the Agent.
-- Nested agent applications use the caller's policy even across app IDs.
SELECT coalesce(a.tracing,'')::text AS policy,
       (p.parent_call_id IS NOT NULL)::boolean AS nested,
       coalesce(p.parent_call_id::text,'')::text AS parent_call,
       coalesce(r.id::text,original.trace_run_id::text,'')::text AS trace_run,
       coalesce(r.call_capture_enabled,r.capture_agent,original.trace_capture_agent,false)::boolean AS enabled,
       coalesce(r.call_capture_content,r.capture_content,original.trace_capture_content,false)::boolean AS content
FROM agent_call_parent_runs p
LEFT JOIN apps a ON a.tenant_id=p.tenant_id AND a.id=p.app_id
LEFT JOIN application_trace_runs r ON p.parent_call_id IS NULL
 AND r.tenant_id=p.tenant_id AND r.app_id=p.app_id
 AND ((p.surface='agent_app' AND r.source_kind='message' AND r.source_id=p.source_message_id)
   OR (p.surface='workflow' AND r.source_kind='workflow' AND r.source_id=p.workflow_run_id))
LEFT JOIN agent_calls c ON c.id=p.parent_call_id AND c.tenant_id=p.tenant_id AND c.root_run_id=p.root_run_id
 AND c.target_kind='dify' AND c.target_id=p.parent_agent_id
LEFT JOIN agent_call_parent_runs original ON original.id=c.parent_run_id
 AND original.tenant_id=c.tenant_id AND original.root_run_id=c.root_run_id
WHERE p.id=sqlc.arg(launch)::text::uuid AND p.tenant_id=sqlc.arg(tenant)::text::uuid
 AND p.app_id=sqlc.arg(app)::text::uuid AND p.root_run_id=sqlc.arg(root)::text::uuid
 AND p.parent_agent_id=sqlc.arg(agent)::text::uuid AND p.trace_capture_agent IS NULL
FOR UPDATE OF p;

-- name: FreezeCallTrace :exec
UPDATE agent_call_parent_runs SET trace_capture_agent=sqlc.arg(enabled),trace_capture_content=sqlc.arg(content),
 trace_run_id=nullif(sqlc.arg(trace_run)::text,'')::uuid,trace_invocation_id=nullif(sqlc.arg(invocation)::text,'')::uuid
WHERE id=sqlc.arg(launch)::text::uuid AND tenant_id=sqlc.arg(tenant)::text::uuid AND trace_capture_agent IS NULL;

-- name: BoundTraceCall :one
SELECT r.id::text AS trace_run,i.id::text AS invocation
FROM agent_calls c JOIN agent_call_parent_runs p ON p.id=c.parent_run_id
 AND p.tenant_id=c.tenant_id AND p.root_run_id=c.root_run_id
JOIN application_trace_runs r ON r.id=p.trace_run_id AND r.tenant_id=p.tenant_id AND r.capture_agent
JOIN apps a ON a.id=r.app_id AND a.tenant_id=r.tenant_id
JOIN application_trace_invocations i ON i.id=p.trace_invocation_id AND i.run_id=r.id
 AND i.agent_id=p.parent_agent_id AND i.agent_call_id IS NOT DISTINCT FROM p.parent_call_id
WHERE c.tenant_id=sqlc.arg(tenant)::text::uuid AND c.id=sqlc.arg(call_id)::text::uuid
 AND c.root_run_id=sqlc.arg(root)::text::uuid AND c.parent_run_id=sqlc.arg(launch)::text::uuid
 AND c.dispatch_token=sqlc.arg(token)::text::uuid AND c.target_id=sqlc.arg(target)::text::uuid
 AND c.target_kind IN ('dify','temporary') AND p.trace_capture_agent;
