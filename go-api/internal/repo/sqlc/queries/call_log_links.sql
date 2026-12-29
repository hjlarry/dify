-- name: LogLinkOwner :one
-- Verify either the origin of a completed native message or a continuation
-- of the selected call in the very same target context.
SELECT p.id::text AS parent,p.parent_agent_id::text AS agent,p.app_id::text AS app,p.surface,
 p.conversation_id,p.workflow_run_id,p.parent_node_execution_id,p.parent_call_id,p.source_message_id
FROM agent_calls k JOIN agent_call_parent_runs p
 ON p.id=k.parent_run_id AND p.tenant_id=k.tenant_id AND p.root_run_id=k.root_run_id
WHERE k.tenant_id=sqlc.arg(tenant)::text::uuid AND k.id=sqlc.arg(linked)::text::uuid AND (
 (sqlc.arg(caller)::boolean AND k.terminal_at IS NOT NULL AND k.target_kind='dify'
   AND k.context_id=nullif(sqlc.arg(conversation)::text,'')::uuid AND k.target_id=nullif(sqlc.arg(target)::text,'')::uuid
   AND EXISTS(SELECT 1 FROM agents g JOIN agent_call_contexts x
     ON x.parent_agent_id=g.id AND x.tenant_id=g.tenant_id
     WHERE g.tenant_id=p.tenant_id AND g.id=p.parent_agent_id AND g.status='active' AND g.agent_kind='dify_agent'
      AND g.archived_at IS NULL AND x.id=k.context_id AND x.target_kind=k.target_kind AND x.target_id=k.target_id
      AND x.app_id=p.app_id AND x.surface=p.surface AND x.principal_kind=p.principal_kind AND x.principal_id=p.principal_id
      AND x.conversation_id IS NOT DISTINCT FROM p.conversation_id AND x.workflow_run_id IS NOT DISTINCT FROM p.workflow_run_id
      AND x.parent_node_execution_id IS NOT DISTINCT FROM p.parent_node_execution_id))
 OR (NOT sqlc.arg(caller)::boolean AND EXISTS(SELECT 1 FROM agent_calls current_call
    JOIN agent_call_parent_runs owner ON owner.id=current_call.parent_run_id AND owner.tenant_id=current_call.tenant_id
     AND owner.root_run_id=current_call.root_run_id
    WHERE current_call.id=nullif(sqlc.arg(selected)::text,'')::uuid AND current_call.tenant_id=k.tenant_id
      AND owner.id=nullif(sqlc.arg(current_parent)::text,'')::uuid AND current_call.previous_call_id=k.id
      AND current_call.context_id=k.context_id AND current_call.target_id=k.target_id AND current_call.target_kind=k.target_kind
      AND owner.principal_kind=p.principal_kind AND owner.principal_id=p.principal_id))
);

-- name: LogCallerNode :many
SELECT n.id::text AS execution,n.node_id,n.node_execution_id AS graph_id
FROM workflow_node_executions n JOIN workflow_runs r ON r.id=n.workflow_run_id AND r.tenant_id=n.tenant_id
 AND r.app_id=n.app_id AND r.workflow_id=n.workflow_id
JOIN workflow_agent_node_bindings b ON b.tenant_id=n.tenant_id AND b.app_id=n.app_id
 AND b.workflow_id=n.workflow_id AND b.node_id=n.node_id AND b.workflow_version=r.version
WHERE n.tenant_id=sqlc.arg(tenant)::text::uuid AND n.app_id=sqlc.arg(app)::text::uuid
 AND n.workflow_run_id=sqlc.arg(run)::text::uuid AND n.node_type='agent' AND n.triggered_from='workflow-run'
 AND r.triggered_from<>'debugging' AND r.version<>'draft' AND b.agent_id=sqlc.arg(agent)::text::uuid
 AND (n.id=sqlc.arg(attempt)::text::uuid OR lower(replace(n.node_execution_id,'-',''))=replace(sqlc.arg(attempt)::text,'-',''))
 AND (sqlc.arg(actor)::text='' OR (n.created_by_role=sqlc.arg(actor_role)::text AND n.created_by=nullif(sqlc.arg(actor)::text,'')::uuid))
LIMIT 2;

-- name: CallTraceLink :many
SELECT r.id::text AS trace,i.id::text AS invocation,i.span_id,coalesce(r.span_urls->>i.span_id,'')::text AS span_url,
 r.app_id::text AS app,r.source_kind,coalesce(root.parent_agent_id::text,'')::text AS agent
FROM agent_call_parent_runs p JOIN application_trace_runs r
 ON r.tenant_id=p.tenant_id AND r.id=p.trace_run_id AND r.state='accepted'
JOIN application_trace_invocations i ON i.run_id=r.id AND i.agent_call_id=sqlc.arg(call_id)::text::uuid AND i.finalized
LEFT JOIN agent_call_parent_runs root ON r.source_kind='message' AND root.tenant_id=p.tenant_id
 AND root.id=p.root_run_id AND root.root_run_id=root.id AND root.app_id=r.app_id
 AND root.source_message_id=r.source_id AND root.parent_call_id IS NULL
WHERE p.id=sqlc.arg(parent)::text::uuid AND p.tenant_id=sqlc.arg(tenant)::text::uuid;
