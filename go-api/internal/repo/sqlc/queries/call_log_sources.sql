-- name: MessageCallLogRoot :one
SELECT coalesce(p.id::text,'')::text AS parent_id
FROM messages m JOIN conversations c ON c.id=m.conversation_id AND c.app_id=m.app_id AND NOT c.is_deleted
LEFT JOIN agent_call_parent_runs p ON p.tenant_id=sqlc.arg(tenant)::text::uuid AND p.app_id=c.app_id
 AND p.id=sqlc.arg(root)::text::uuid AND p.root_run_id=p.id AND p.conversation_id=c.id
 AND p.parent_agent_id=sqlc.arg(agent)::text::uuid AND p.surface='agent_app' AND p.parent_call_id IS NULL
WHERE m.app_id=sqlc.arg(app)::text::uuid AND m.id=sqlc.arg(message)::text::uuid
 AND c.id=sqlc.arg(conversation)::text::uuid;

-- name: NativeCallLogTarget :one
SELECT k.id::text AS call_id,k.context_id::text AS conversation,k.parent_run_id::text AS parent,
 k.root_run_id::text AS root,k.snapshot_id,k.execution_ref,k.status,coalesce(m.message_metadata,'')::text AS metadata,
 coalesce(p.native_run_id::text,'')::text AS child_execution
FROM agent_calls k JOIN messages m ON m.id=k.id AND m.conversation_id=k.context_id
JOIN conversations c ON c.id=k.context_id AND c.app_id=m.app_id AND NOT c.is_deleted
LEFT JOIN agent_call_parent_runs p ON p.id=k.id AND p.parent_call_id=k.id
 AND p.tenant_id=k.tenant_id AND p.app_id=m.app_id AND p.root_run_id=k.root_run_id
 AND p.parent_agent_id=k.target_id AND p.surface='agent_app' AND p.conversation_id=c.id
WHERE k.id=sqlc.arg(source)::text::uuid AND k.tenant_id=sqlc.arg(tenant)::text::uuid
 AND k.target_kind='dify' AND k.target_id=sqlc.arg(agent)::text::uuid AND m.app_id=sqlc.arg(app)::text::uuid;

-- name: DraftCallExecution :one
SELECT coalesce(n.workflow_run_id::text,'')::text AS run_id,n.node_execution_id AS graph_id
FROM workflow_node_executions n JOIN workflows w ON w.id=n.workflow_id AND w.tenant_id=n.tenant_id
 AND w.app_id=n.app_id AND w.version='draft'
WHERE n.id=sqlc.arg(execution)::text::uuid AND n.tenant_id=sqlc.arg(tenant)::text::uuid
 AND n.app_id=sqlc.arg(app)::text::uuid AND n.node_id=sqlc.arg(node)::text
 AND n.triggered_from IN ('single-step','workflow-run');

-- name: PublishedCallExecution :one
SELECT coalesce(n.node_execution_id,'')::text AS graph_id FROM workflow_node_executions n
WHERE n.tenant_id=sqlc.arg(tenant)::text::uuid AND n.app_id=sqlc.arg(app)::text::uuid
 AND n.workflow_id=sqlc.arg(workflow)::text::uuid AND n.workflow_run_id=sqlc.arg(run)::text::uuid
 AND n.id=sqlc.arg(execution)::text::uuid
 AND (sqlc.arg(actor)::text='' OR (n.triggered_from='workflow-run' AND n.node_type='agent'
    AND n.created_by_role=sqlc.arg(actor_role)::text AND n.created_by=nullif(sqlc.arg(actor)::text,'')::uuid));

-- name: WorkflowLogParents :many
SELECT p.id::text AS parent_id FROM agent_call_parent_runs p
WHERE p.tenant_id=sqlc.arg(tenant)::text::uuid AND p.app_id=sqlc.arg(app)::text::uuid
 AND p.root_run_id=sqlc.arg(root)::text::uuid AND p.workflow_run_id IS NOT DISTINCT FROM nullif(sqlc.arg(run)::text,'')::uuid
 AND p.surface='workflow' AND p.parent_call_id IS NULL
 AND (sqlc.arg(actor)::text='' OR (p.principal_id=nullif(sqlc.arg(actor)::text,'')::uuid
   AND p.principal_kind=sqlc.arg(kind)::text AND p.conversation_id IS NULL AND p.source_message_id IS NULL))
 AND (p.parent_node_execution_id=ANY(sqlc.arg(attempts)::text[]::uuid[])
   OR (sqlc.arg(whole_run)::boolean AND (sqlc.arg(actor)::text='' OR EXISTS (
     SELECT 1 FROM workflow_node_executions n WHERE n.tenant_id=p.tenant_id AND n.app_id=p.app_id
       AND n.workflow_id=nullif(sqlc.arg(workflow)::text,'')::uuid AND n.workflow_run_id=p.workflow_run_id
       AND n.triggered_from='workflow-run' AND n.node_type='agent'
       AND n.created_by_role=sqlc.arg(actor_role)::text AND n.created_by=p.principal_id
       AND (n.id=p.parent_node_execution_id OR lower(replace(n.node_execution_id,'-',''))=replace(p.parent_node_execution_id::text,'-',''))
   ))))
ORDER BY p.id;

-- name: DirectLogCallOwner :one
SELECT k.parent_run_id::text AS parent FROM agent_calls k
WHERE k.id=sqlc.arg(call_id)::text::uuid AND k.tenant_id=sqlc.arg(tenant)::text::uuid
 AND k.root_run_id=sqlc.arg(root)::text::uuid AND k.parent_run_id=ANY(sqlc.arg(parents)::text[]::uuid[])
 AND k.target_kind IN ('dify','temporary','external');

-- name: CallLogDeliveries :many
-- An absent tool file is distinguishable from a denied file only for its owner.
SELECT d.file_id::text AS id,d.name,d.size,coalesce(t.file_key,'')::text AS object_key
FROM agent_call_files d JOIN agent_calls k ON k.id=d.call_id AND k.tenant_id=d.tenant_id
JOIN agent_call_parent_runs p ON p.id=k.parent_run_id AND p.tenant_id=k.tenant_id AND p.root_run_id=k.root_run_id
LEFT JOIN tool_files t ON t.id=d.file_id
WHERE d.tenant_id=sqlc.arg(tenant)::text::uuid AND d.call_id=sqlc.arg(call_id)::text::uuid
 AND d.file_id=ANY(sqlc.arg(files)::text[]::uuid[])
 AND p.root_run_id=sqlc.arg(root)::text::uuid AND p.id=sqlc.arg(parent)::text::uuid
 AND p.principal_kind='account' AND p.principal_id=sqlc.arg(account)::text::uuid
 AND (t.id IS NULL OR (t.tenant_id=p.tenant_id AND t.user_id=p.principal_id));
