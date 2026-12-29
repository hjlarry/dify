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
SELECT coalesce(c.config_snapshot,d.config_snapshot,'')::text AS config
FROM agents a LEFT JOIN agent_config_snapshots c
 ON c.tenant_id=a.tenant_id AND c.agent_id=a.id AND c.id=sqlc.arg(version)::text::uuid
 AND sqlc.arg(kind)::text='snapshot'
LEFT JOIN agent_config_drafts d
 ON d.tenant_id=a.tenant_id AND d.agent_id=a.id AND d.id=sqlc.arg(version)::text::uuid
 AND ((sqlc.arg(kind)::text='draft' AND d.draft_type='draft' AND d.account_id IS NULL)
  OR (sqlc.arg(kind)::text='build_draft' AND d.draft_type='debug_build' AND d.account_id=nullif(sqlc.arg(owner_id)::text,'')::uuid))
WHERE a.id=sqlc.arg(agent)::text::uuid AND a.tenant_id=sqlc.arg(tenant)::text::uuid
 AND a.status='active' AND a.agent_kind='dify_agent';

-- name: AgentKnowledgeExecution :one
-- Reports can arrive after the last event. Recheck current binding and user
-- even then. Preparation additionally requires the active execution lease.
SELECT s.config_snapshot FROM apps a
JOIN agents g ON g.tenant_id=a.tenant_id AND g.id=sqlc.arg(agent)::text::uuid
 AND g.status='active' AND g.agent_kind='dify_agent'
JOIN agent_config_snapshots s ON s.agent_id=g.id AND s.tenant_id=g.tenant_id AND s.id=sqlc.arg(snapshot)::text::uuid
WHERE a.id=sqlc.arg(app)::text::uuid AND a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.status='normal'
 AND ((sqlc.arg(actor_role)::text='end-user' AND EXISTS (
 SELECT 1 FROM end_users u WHERE u.id=sqlc.arg(actor)::text::uuid AND u.tenant_id=a.tenant_id AND u.app_id=a.id))
 OR (sqlc.arg(actor_role)::text='account' AND EXISTS (
 SELECT 1 FROM tenant_account_joins j JOIN accounts u ON j.account_id=u.id AND u.status='active'
 WHERE j.tenant_id=a.tenant_id AND j.account_id=sqlc.arg(actor)::text::uuid)))
 AND ((sqlc.arg(workflow)::text='' AND a.mode='agent' AND a.id IN (g.app_id,g.backing_app_id))
 OR (a.mode IN ('advanced-chat','workflow') AND EXISTS (
 SELECT 1 FROM workflow_agent_node_bindings b WHERE b.tenant_id=a.tenant_id AND b.app_id=a.id
 AND b.workflow_id=nullif(sqlc.arg(workflow)::text,'')::uuid AND b.node_id=sqlc.arg(node)::text
 AND b.agent_id=g.id AND b.current_snapshot_id=s.id)));

-- name: AgentDebugCaller :many
-- Model and tool calls require one live message. Late KnowledgeFS reports
-- still need the current debug mapping, owner, generation and active sandbox.
WITH live AS (
 SELECT l.task_id,m.id,m.conversation_id
 FROM go_message_tasks l JOIN messages m ON m.id=l.message_id AND m.app_id=l.app_id
 WHERE sqlc.arg(require_live)::boolean AND l.tenant_id=sqlc.arg(tenant)::text::uuid
 AND m.app_id=sqlc.arg(app)::text::uuid AND m.conversation_id=sqlc.arg(conversation)::text::uuid
 AND m.from_source='console' AND m.from_account_id=sqlc.arg(actor)::text::uuid AND m.from_end_user_id IS NULL
 AND m.invoke_from='debugger' AND NOT l.stopping AND l.expires_at>clock_timestamp()
 LIMIT 2
)
SELECT coalesce(l.task_id::text,'')::text AS task,coalesce(l.id::text,'')::text AS message_id,
 b.id::text AS participant,d.config_snapshot
FROM agent_debug_conversations x JOIN conversations c ON c.id=x.conversation_id AND c.app_id=x.app_id
JOIN apps a ON a.id=x.app_id AND a.tenant_id=x.tenant_id AND a.mode='agent' AND a.status='normal'
JOIN agents g ON g.tenant_id=x.tenant_id AND g.id=x.agent_id AND g.status='active' AND g.agent_kind='dify_agent'
 AND a.id=coalesce(g.backing_app_id,g.app_id)
JOIN agent_config_drafts d ON d.tenant_id=x.tenant_id AND d.agent_id=x.agent_id AND d.draft_type=x.draft_type
 AND d.id=sqlc.arg(version)::text::uuid
JOIN agent_workspace_bindings b ON b.tenant_id=x.tenant_id AND b.app_id=x.app_id AND b.agent_id=x.agent_id
 AND b.agent_config_version_kind=sqlc.arg(kind)::text AND b.agent_config_version_id=d.id AND b.status='active'
 AND b.base_home_snapshot_id IS NOT DISTINCT FROM d.home_snapshot_id
 AND b.id=CASE WHEN d.draft_type='debug_build' THEN d.agent_workspace_binding_id ELSE c.agent_workspace_binding_id END
JOIN agent_workspaces w ON w.id=b.workspace_id AND w.tenant_id=x.tenant_id AND w.app_id=x.app_id
 AND w.owner_scope_key='root' AND w.status='active' AND w.active_guard=1
JOIN tenant_account_joins j ON j.tenant_id=x.tenant_id AND j.account_id=x.account_id
JOIN accounts u ON u.id=j.account_id AND u.status='active'
LEFT JOIN live l ON l.conversation_id=x.conversation_id
WHERE x.tenant_id=sqlc.arg(tenant)::text::uuid AND x.agent_id=sqlc.arg(agent)::text::uuid
 AND x.app_id=sqlc.arg(app)::text::uuid AND x.account_id=sqlc.arg(actor)::text::uuid
 AND x.conversation_id=sqlc.arg(conversation)::text::uuid AND c.mode='agent' AND NOT c.is_deleted
 AND c.from_source='console' AND c.from_account_id=x.account_id AND c.from_end_user_id IS NULL
 AND ((sqlc.arg(kind)::text='draft' AND d.draft_type='draft' AND d.account_id IS NULL AND d.draft_owner_key=''
  AND w.owner_type='conversation' AND w.owner_id=c.id)
 OR (sqlc.arg(kind)::text='build_draft' AND d.draft_type='debug_build' AND d.account_id=x.account_id
  AND d.draft_owner_key=x.account_id::text AND w.owner_type='build_draft' AND w.owner_id=d.id))
 AND (NOT sqlc.arg(require_live)::boolean OR l.id IS NOT NULL)
LIMIT 2;
