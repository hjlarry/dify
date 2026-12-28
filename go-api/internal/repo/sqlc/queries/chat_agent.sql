-- name: PublishedConversationAgent :one
WITH selected AS (
 SELECT g.id,g.tenant_id,g.scope,g.source,g.app_id,g.active_config_snapshot_id FROM agents g JOIN apps a ON a.tenant_id=g.tenant_id
 WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.id=sqlc.arg(app)::text::uuid AND a.mode='agent' AND a.status='normal'
   AND ((g.app_id=a.id AND g.scope='roster' AND g.source IN ('agent_app','imported')) OR g.backing_app_id=a.id)
   AND g.status='active' AND g.agent_kind='dify_agent'
 ORDER BY g.created_at DESC,g.id DESC LIMIT 1
)
SELECT g.id::text AS agent_id,s.id::text AS snapshot_id,s.config_snapshot,
       coalesce(s.home_snapshot_id::text,'')::text AS home_id
FROM selected g
LEFT JOIN agent_workspace_bindings b ON b.id=nullif(sqlc.arg(participant)::text,'')::uuid
 AND b.tenant_id=g.tenant_id AND b.app_id=sqlc.arg(app)::text::uuid AND b.agent_id=g.id
 AND b.status='active' AND b.agent_config_version_kind='snapshot'
LEFT JOIN agent_workspaces w ON w.id=b.workspace_id AND w.tenant_id=b.tenant_id AND w.app_id=b.app_id
 AND w.owner_type='conversation' AND w.owner_id=sqlc.arg(conversation)::text::uuid AND w.owner_scope_key='root'
 AND w.status='active' AND w.active_guard=1
JOIN agent_config_snapshots s ON s.tenant_id=g.tenant_id AND s.agent_id=g.id
 AND s.id=CASE WHEN sqlc.arg(participant)::text='' THEN g.active_config_snapshot_id ELSE b.agent_config_version_id END
WHERE g.active_config_snapshot_id IS NOT NULL AND (NOT (g.source='agent_app' OR (g.source='imported' AND g.scope='roster' AND g.app_id IS NOT NULL)) OR EXISTS (
   SELECT 1 FROM agent_config_revisions r WHERE r.tenant_id=g.tenant_id AND r.agent_id=g.id
    AND r.current_snapshot_id=g.active_config_snapshot_id
    AND r.operation IN ('publish_draft','save_current_version','save_new_version','save_new_agent','save_to_roster','restore_version')))
 AND (sqlc.arg(participant)::text='' OR (w.id IS NOT NULL AND b.base_home_snapshot_id IS NOT DISTINCT FROM s.home_snapshot_id))
FOR SHARE OF s;

-- name: LockConversationAgent :one
SELECT coalesce(c.agent_workspace_binding_id::text,'')::text AS participant
 FROM messages m JOIN conversations c ON m.conversation_id=c.id AND m.app_id=c.app_id JOIN apps a ON a.id=c.app_id
 JOIN go_message_tasks l ON l.message_id=m.id AND l.app_id=a.id AND l.tenant_id=a.tenant_id
 WHERE m.app_id=sqlc.arg(app)::text::uuid AND a.tenant_id=sqlc.arg(tenant)::text::uuid
 AND NOT c.is_deleted AND ((sqlc.arg(actor_role)::text='end-user' AND c.from_source='api' AND c.from_end_user_id=sqlc.arg(actor)::text::uuid AND c.from_account_id IS NULL)
  OR (sqlc.arg(actor_role)::text='account' AND c.from_source='console' AND c.from_account_id=sqlc.arg(actor)::text::uuid AND c.from_end_user_id IS NULL))
 AND ((sqlc.arg(actor_role)::text='end-user' AND m.from_source='api' AND m.from_end_user_id=sqlc.arg(actor)::text::uuid AND m.from_account_id IS NULL)
  OR (sqlc.arg(actor_role)::text='account' AND m.from_source='console' AND m.from_account_id=sqlc.arg(actor)::text::uuid AND m.from_end_user_id IS NULL))
 AND c.id=sqlc.arg(conversation)::text::uuid AND m.id=sqlc.arg(message_id)::text::uuid
 AND a.mode='agent' AND c.mode='agent' AND a.status='normal'
 AND l.task_id=sqlc.arg(task)::text::uuid AND NOT l.stopping AND l.expires_at>clock_timestamp()
 FOR UPDATE OF l,c;

-- name: AttachConversationAgent :execrows
UPDATE conversations SET agent_workspace_binding_id=sqlc.arg(participant)::text::uuid
WHERE app_id=sqlc.arg(app)::text::uuid AND id=sqlc.arg(conversation)::text::uuid AND NOT is_deleted
 AND agent_workspace_binding_id IS NULL AND mode='agent';

-- name: SaveConversationAgent :execrows
WITH live AS (
 SELECT c.agent_workspace_binding_id AS binding_id
 FROM messages m JOIN conversations c ON m.conversation_id=c.id AND m.app_id=c.app_id JOIN apps a ON a.id=c.app_id
 JOIN go_message_tasks l ON l.message_id=m.id AND l.app_id=a.id AND l.tenant_id=a.tenant_id
 WHERE m.app_id=sqlc.arg(app)::text::uuid AND a.tenant_id=sqlc.arg(tenant)::text::uuid
 AND NOT c.is_deleted AND ((sqlc.arg(actor_role)::text='end-user' AND c.from_source='api' AND c.from_end_user_id=sqlc.arg(actor)::text::uuid AND c.from_account_id IS NULL)
  OR (sqlc.arg(actor_role)::text='account' AND c.from_source='console' AND c.from_account_id=sqlc.arg(actor)::text::uuid AND c.from_end_user_id IS NULL))
 AND ((sqlc.arg(actor_role)::text='end-user' AND m.from_source='api' AND m.from_end_user_id=sqlc.arg(actor)::text::uuid AND m.from_account_id IS NULL)
  OR (sqlc.arg(actor_role)::text='account' AND m.from_source='console' AND m.from_account_id=sqlc.arg(actor)::text::uuid AND m.from_end_user_id IS NULL))
 AND c.id=sqlc.arg(conversation)::text::uuid AND m.id=sqlc.arg(message_id)::text::uuid
 AND a.mode='agent' AND c.mode='agent' AND a.status='normal'
 AND l.task_id=sqlc.arg(task)::text::uuid AND (NOT l.stopping OR sqlc.arg(settling)::boolean) AND l.expires_at>clock_timestamp()
 FOR UPDATE OF l,c
)
UPDATE agent_workspace_bindings b SET session_snapshot=sqlc.arg(state)::text,updated_at=now()
FROM agent_workspaces w,live l
WHERE b.id=l.binding_id AND b.id=sqlc.arg(participant)::text::uuid AND b.tenant_id=sqlc.arg(tenant)::text::uuid
 AND b.app_id=sqlc.arg(app)::text::uuid AND b.agent_id=sqlc.arg(agent)::text::uuid
 AND b.agent_config_version_kind='snapshot' AND b.agent_config_version_id=sqlc.arg(snapshot)::text::uuid
 AND b.status='active' AND b.backend_binding_ref=sqlc.arg(binding_ref)::text
 AND coalesce(b.session_snapshot,'')=sqlc.arg(previous)::text
 AND w.id=b.workspace_id AND w.tenant_id=b.tenant_id AND w.app_id=b.app_id AND w.status='active' AND w.active_guard=1
 AND w.owner_type='conversation' AND w.owner_id=sqlc.arg(conversation)::text::uuid AND w.owner_scope_key='root';

-- name: DeleteAgentAnswerSegment :execrows
WITH live AS (
 SELECT m.id
 FROM messages m JOIN conversations c ON m.conversation_id=c.id AND m.app_id=c.app_id JOIN apps a ON a.id=c.app_id
 JOIN go_message_tasks l ON l.message_id=m.id AND l.app_id=a.id AND l.tenant_id=a.tenant_id
 WHERE m.app_id=sqlc.arg(app)::text::uuid AND a.tenant_id=sqlc.arg(tenant)::text::uuid
 AND NOT c.is_deleted AND ((sqlc.arg(actor_role)::text='end-user' AND c.from_source='api' AND c.from_end_user_id=sqlc.arg(actor)::text::uuid AND c.from_account_id IS NULL)
  OR (sqlc.arg(actor_role)::text='account' AND c.from_source='console' AND c.from_account_id=sqlc.arg(actor)::text::uuid AND c.from_end_user_id IS NULL))
 AND ((sqlc.arg(actor_role)::text='end-user' AND m.from_source='api' AND m.from_end_user_id=sqlc.arg(actor)::text::uuid AND m.from_account_id IS NULL)
  OR (sqlc.arg(actor_role)::text='account' AND m.from_source='console' AND m.from_account_id=sqlc.arg(actor)::text::uuid AND m.from_end_user_id IS NULL))
 AND c.id=sqlc.arg(conversation)::text::uuid AND m.id=sqlc.arg(message_id)::text::uuid
 AND a.mode='agent' AND c.mode='agent' AND a.status='normal'
 AND l.task_id=sqlc.arg(task)::text::uuid AND NOT l.stopping AND l.expires_at>clock_timestamp()
 FOR UPDATE OF l,c
)
DELETE FROM message_agent_thoughts t USING live l WHERE t.message_id=l.id AND t.id=sqlc.arg(thought)::text::uuid
 AND coalesce(t.thought,'')='' AND coalesce(t.tool,'')='' AND coalesce(t.observation,'')='' AND coalesce(t.tool_input,'')='';

-- name: SettleAgentTool :execrows
UPDATE message_agent_thoughts SET tool_meta_str=sqlc.arg(meta)::text
WHERE id=sqlc.arg(thought)::text::uuid AND message_id=sqlc.arg(message_id)::text::uuid
 AND tool_meta_str::jsonb #>> '{agent_v2_tool_activity,status}' IN ('started','running');
