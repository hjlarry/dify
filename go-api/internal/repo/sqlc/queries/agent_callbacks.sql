-- name: AgentCallbackApp :one
SELECT (CASE WHEN tenant_id=sqlc.arg(tenant)::text::uuid THEN mode ELSE '' END)::text AS mode
FROM apps WHERE id=sqlc.arg(app)::text::uuid AND status='normal';

-- name: AgentMessageCaller :many
SELECT l.task_id::text AS task,m.id::text AS message_id,b.id::text AS participant,s.config_snapshot
 FROM messages m JOIN conversations c ON m.conversation_id=c.id AND m.app_id=c.app_id JOIN apps a ON a.id=c.app_id
 JOIN go_message_tasks l ON l.message_id=m.id AND l.app_id=a.id AND l.tenant_id=a.tenant_id
 JOIN agent_workspace_bindings b ON b.id=c.agent_workspace_binding_id AND b.tenant_id=a.tenant_id AND b.app_id=a.id
 AND b.agent_id=sqlc.arg(agent)::text::uuid AND b.agent_config_version_kind='snapshot'
 AND b.agent_config_version_id=sqlc.arg(snapshot)::text::uuid AND b.status='active'
JOIN agent_workspaces w ON w.id=b.workspace_id AND w.tenant_id=b.tenant_id AND w.app_id=b.app_id
 AND w.status='active' AND w.active_guard=1
JOIN agents g ON g.id=b.agent_id AND g.tenant_id=b.tenant_id AND g.status='active' AND g.agent_kind='dify_agent'
JOIN agent_config_snapshots s ON s.tenant_id=b.tenant_id AND s.agent_id=b.agent_id AND s.id=b.agent_config_version_id
 WHERE m.app_id=sqlc.arg(app)::text::uuid AND a.tenant_id=sqlc.arg(tenant)::text::uuid
 AND NOT c.is_deleted AND ((sqlc.arg(actor_role)::text='end-user' AND c.from_source='api' AND c.from_end_user_id=sqlc.arg(actor)::text::uuid AND c.from_account_id IS NULL)
  OR (sqlc.arg(actor_role)::text='account' AND c.from_source='console' AND c.from_account_id=sqlc.arg(actor)::text::uuid AND c.from_end_user_id IS NULL))
 AND ((sqlc.arg(actor_role)::text='end-user' AND m.from_source='api' AND m.from_end_user_id=sqlc.arg(actor)::text::uuid AND m.from_account_id IS NULL)
  OR (sqlc.arg(actor_role)::text='account' AND m.from_source='console' AND m.from_account_id=sqlc.arg(actor)::text::uuid AND m.from_end_user_id IS NULL))
 AND c.id=sqlc.arg(conversation)::text::uuid
 AND a.mode='agent' AND c.mode='agent' AND a.status='normal'
 AND NOT l.stopping AND l.expires_at>clock_timestamp()
 AND w.owner_type='conversation' AND w.owner_id=c.id AND w.owner_scope_key='root'
LIMIT 2;

-- name: AgentNodeCaller :one
SELECT b.id::text AS participant,s.config_snapshot,coalesce(j.task_id::text,'')::text AS task,
       coalesce(j.lease::text,'')::text AS lease,
       coalesce(m.id::text,'')::text AS message_id
FROM workflow_node_executions x JOIN apps a ON a.id=x.app_id AND a.tenant_id=x.tenant_id
JOIN agent_workspace_bindings b ON b.id=x.agent_workspace_binding_id AND b.tenant_id=a.tenant_id AND b.app_id=a.id
 AND b.agent_id=sqlc.arg(agent)::text::uuid AND b.agent_config_version_kind='snapshot'
 AND b.agent_config_version_id=sqlc.arg(snapshot)::text::uuid AND b.status='active'
JOIN agent_workspaces w ON w.id=b.workspace_id AND w.tenant_id=b.tenant_id AND w.app_id=b.app_id
 AND w.status='active' AND w.active_guard=1
JOIN agents g ON g.id=b.agent_id AND g.tenant_id=b.tenant_id AND g.status='active' AND g.agent_kind='dify_agent'
JOIN agent_config_snapshots s ON s.tenant_id=b.tenant_id AND s.agent_id=b.agent_id AND s.id=b.agent_config_version_id
LEFT JOIN workflow_runs r ON r.id=x.workflow_run_id AND r.tenant_id=x.tenant_id
LEFT JOIN go_workflow_jobs j ON j.run_id=r.id AND j.tenant_id=r.tenant_id AND j.app_id=r.app_id
LEFT JOIN messages m ON m.workflow_run_id=r.id AND m.app_id=x.app_id
WHERE x.tenant_id=sqlc.arg(tenant)::text::uuid AND x.app_id=sqlc.arg(app)::text::uuid
 AND x.workflow_id=sqlc.arg(workflow)::text::uuid AND x.id=sqlc.arg(execution)::text::uuid
 AND x.node_id=sqlc.arg(node)::text AND x.node_type IN ('agent','agent-v2') AND x.status='running'
 AND x.workflow_run_id IS NOT DISTINCT FROM nullif(sqlc.arg(run_id)::text,'')::uuid
 AND replace(x.created_by_role,'_','-')=sqlc.arg(actor_role)::text AND x.created_by=sqlc.arg(actor)::text::uuid
 AND a.status='normal' AND a.mode IN ('workflow','advanced-chat')
 AND ((x.workflow_run_id IS NULL AND x.triggered_from='single-step' AND x.created_by_role='account'
   AND ((a.mode='workflow' AND sqlc.arg(conversation)::text='') OR (a.mode='advanced-chat' AND EXISTS (
       SELECT 1 FROM conversations c WHERE c.id=nullif(sqlc.arg(conversation)::text,'')::uuid
         AND c.app_id=x.app_id AND c.from_account_id=x.created_by AND c.from_source='console'
         AND c.invoke_from='debugger' AND c.status='normal' AND NOT c.is_deleted
         AND (w.owner_type!='conversation' OR w.owner_id=c.id)))))
   OR (m.conversation_id IS NOT DISTINCT FROM nullif(sqlc.arg(conversation)::text,'')::uuid
       AND j.state='running' AND j.lease IS NOT NULL AND j.available_at>clock_timestamp()
       AND r.stop_requested_at IS NULL AND r.status='running'));

-- name: AgentDatasetScope :one
SELECT count(*) AS found,count(*) FILTER (WHERE tenant_id=sqlc.arg(tenant)::text::uuid) AS owned
FROM datasets WHERE id=ANY(sqlc.arg(datasets)::text[]::uuid[]);

-- name: AgentConfigForRuntime :one
SELECT coalesce(c.config_snapshot,'')::text AS config
FROM agents a LEFT JOIN agent_config_snapshots c
 ON c.tenant_id=a.tenant_id AND c.agent_id=a.id AND c.id=sqlc.arg(snapshot)::text::uuid
WHERE a.id=sqlc.arg(agent)::text::uuid AND a.tenant_id=sqlc.arg(tenant)::text::uuid
 AND a.status='active' AND a.agent_kind='dify_agent';
