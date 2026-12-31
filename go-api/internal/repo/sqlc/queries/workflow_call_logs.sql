-- name: VisibleWorkflowCallRun :one
-- A Chatflow run is a log source only if exactly one non-debug turn proves
-- ownership. Deleting the workflow version need not delete its conversations.
WITH candidate AS (
 SELECT r.id,r.workflow_id,r.tenant_id,r.app_id,r.created_by,r.created_by_role,r.type,r.triggered_from,r.version
 FROM workflow_runs r
 WHERE r.tenant_id=sqlc.arg(tenant)::text::uuid AND r.app_id=sqlc.arg(app)::text::uuid
   AND r.id=sqlc.arg(run)::text::uuid
), turns AS (
 SELECT r.workflow_id,r.created_by_role,r.created_by,m.invoke_from
 FROM candidate r
 LEFT JOIN workflows w ON w.id=r.workflow_id
 JOIN messages m ON m.workflow_run_id=r.id AND m.app_id=r.app_id AND m.app_mode='advanced-chat'
 JOIN conversations c ON c.id=m.conversation_id AND c.app_id=r.app_id AND c.mode='advanced-chat'
 WHERE sqlc.arg(mode)::text='advanced-chat' AND r.type='chat' AND r.triggered_from='app-run'
   AND r.version NOT IN ('','draft') AND (w.id IS NULL OR
       (w.tenant_id=r.tenant_id AND w.app_id=r.app_id AND w.type='chat' AND w.version=r.version))
   AND m.invoke_from<>'debugger' AND c.invoke_from<>'debugger' AND NOT c.is_deleted AND c.from_source=m.from_source
   AND ((m.from_source='console' AND m.from_account_id=r.created_by AND m.from_end_user_id IS NULL
         AND c.from_account_id=m.from_account_id AND c.from_end_user_id IS NULL
         AND (r.created_by_role='account' OR m.invoke_from='openapi'))
     OR (m.from_source='api' AND m.from_end_user_id=r.created_by AND m.from_account_id IS NULL
         AND r.created_by_role='end_user' AND c.from_account_id IS NULL
         AND (c.from_end_user_id=m.from_end_user_id OR (m.invoke_from='web-app' AND c.invoke_from='web-app'
           AND EXISTS (SELECT 1 FROM end_users owner JOIN end_users guest
             ON guest.app_id=owner.app_id AND guest.tenant_id=owner.tenant_id
             WHERE owner.tenant_id=r.tenant_id AND owner.app_id=r.app_id
               AND owner.id=c.from_end_user_id AND owner.account_id IS NOT NULL
               AND guest.id=m.from_end_user_id AND guest.account_id IS NULL)))))
 LIMIT 2
)
SELECT r.workflow_id::text AS workflow,''::text AS actor,''::text AS actor_role,''::text AS kind
FROM candidate r WHERE sqlc.arg(mode)::text='workflow'
 AND EXISTS (SELECT 1 FROM workflow_app_logs l WHERE l.workflow_run_id=r.id AND l.tenant_id=r.tenant_id AND l.app_id=r.app_id)
UNION ALL
SELECT t.workflow_id::text,t.created_by::text,t.created_by_role::text,
 (CASE WHEN t.invoke_from='openapi' THEN 'end_user' ELSE t.created_by_role END)::text
FROM turns t WHERE (SELECT count(*) FROM turns)=1;

-- name: WorkflowCallNodes :many
SELECT n.id::text AS execution,n.node_id,n.title FROM workflow_node_executions n
WHERE n.tenant_id=sqlc.arg(tenant)::text::uuid AND n.app_id=sqlc.arg(app)::text::uuid
 AND n.workflow_run_id=sqlc.arg(run)::text::uuid AND n.workflow_id=sqlc.arg(workflow)::text::uuid
 AND n.node_type='agent' AND (sqlc.arg(actor)::text='' OR
   (n.triggered_from='workflow-run' AND n.created_by_role=sqlc.arg(actor_role)::text
    AND n.created_by=nullif(sqlc.arg(actor)::text,'')::uuid))
 AND EXISTS (
   SELECT 1 FROM agent_call_parent_runs p JOIN agent_calls k
    ON k.tenant_id=p.tenant_id AND k.root_run_id=p.root_run_id AND k.parent_run_id=p.id
   WHERE p.tenant_id=n.tenant_id AND p.app_id=n.app_id AND p.workflow_run_id=n.workflow_run_id
    AND p.root_run_id=n.workflow_run_id AND p.parent_call_id IS NULL AND p.surface='workflow'
    AND (p.parent_node_execution_id=n.id OR lower(replace(n.node_execution_id,'-',''))=replace(p.parent_node_execution_id::text,'-',''))
    AND (sqlc.arg(actor)::text='' OR (p.principal_id=nullif(sqlc.arg(actor)::text,'')::uuid
         AND p.principal_kind=sqlc.arg(kind)::text AND p.conversation_id IS NULL AND p.source_message_id IS NULL)))
ORDER BY n.index,n.id;

-- name: DraftCallWorkflow :one
SELECT r.workflow_id::text FROM workflow_runs r JOIN workflows w ON w.id=r.workflow_id
 AND w.tenant_id=r.tenant_id AND w.app_id=r.app_id AND w.type=r.type AND w.version='draft'
WHERE r.tenant_id=sqlc.arg(tenant)::text::uuid AND r.app_id=sqlc.arg(app)::text::uuid
 AND r.id=sqlc.arg(run)::text::uuid AND r.type=sqlc.arg(workflow_type)::text AND r.version='draft'
 AND r.triggered_from='debugging' AND r.created_by_role='account' AND r.created_by=sqlc.arg(account)::text::uuid;

-- name: WorkflowPreviewCalls :many
SELECT k.id::text AS call_id,n.node_id,n.id::text AS execution,n.node_execution_id AS graph_id,
 k.status,k.stop_requested_at,k.stop_confirmed_at,k.terminal_at
FROM agent_call_parent_runs p JOIN agent_calls k ON k.parent_run_id=p.id
 AND k.tenant_id=p.tenant_id AND k.root_run_id=p.root_run_id
JOIN workflow_node_executions n ON n.tenant_id=p.tenant_id AND n.app_id=p.app_id
 AND n.workflow_run_id=p.workflow_run_id AND n.workflow_id=sqlc.arg(workflow)::text::uuid
 AND (n.id=p.parent_node_execution_id OR lower(replace(n.node_execution_id,'-',''))=replace(p.parent_node_execution_id::text,'-',''))
WHERE p.tenant_id=sqlc.arg(tenant)::text::uuid AND p.app_id=sqlc.arg(app)::text::uuid
 AND p.root_run_id=sqlc.arg(run)::text::uuid AND p.workflow_run_id=p.root_run_id
 AND p.parent_call_id IS NULL AND p.surface='workflow' AND p.principal_kind='account'
 AND p.principal_id=sqlc.arg(account)::text::uuid AND p.conversation_id IS NULL AND p.source_message_id IS NULL
 AND n.node_type='agent' AND n.triggered_from='workflow-run' AND n.created_by_role='account' AND n.created_by=p.principal_id
 AND (sqlc.arg(cursor_id)::text='' OR k.id>=nullif(sqlc.arg(cursor_id)::text,'')::uuid)
ORDER BY k.id LIMIT sqlc.arg(fetch_count)::int;
