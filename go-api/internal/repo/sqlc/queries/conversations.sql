-- name: ConversationPage :many
SELECT c.id::text AS id,c.name,c.inputs::text AS inputs,c.status,c.created_at,c.updated_at,
 c.introduction
FROM conversations c JOIN apps a ON a.id=c.app_id
WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.id=sqlc.arg(app)::text::uuid
 AND NOT c.is_deleted AND (c.invoke_from IS NULL OR c.invoke_from=sqlc.arg(origin)::text)
 AND ((sqlc.arg(actor_role)::text='end-user' AND c.from_source='api' AND c.from_end_user_id=sqlc.arg(actor)::text::uuid AND c.from_account_id IS NULL)
  OR (sqlc.arg(actor_role)::text='account' AND c.from_source='console' AND c.from_account_id=sqlc.arg(actor)::text::uuid AND c.from_end_user_id IS NULL))
 AND (sqlc.arg(cursor_id)::text='' OR
  CASE WHEN sqlc.arg(reverse_)::boolean THEN
   (CASE WHEN sqlc.arg(created)::boolean THEN c.created_at ELSE c.updated_at END,c.id)
    <(sqlc.arg(cursor_time)::timestamp,nullif(sqlc.arg(cursor_id)::text,'')::uuid)
  ELSE
   (CASE WHEN sqlc.arg(created)::boolean THEN c.created_at ELSE c.updated_at END,c.id)
    >(sqlc.arg(cursor_time)::timestamp,nullif(sqlc.arg(cursor_id)::text,'')::uuid)
  END)
ORDER BY
 CASE WHEN sqlc.arg(reverse_)::boolean THEN CASE WHEN sqlc.arg(created)::boolean THEN c.created_at ELSE c.updated_at END END DESC,
 CASE WHEN sqlc.arg(reverse_)::boolean THEN c.id END DESC,
 CASE WHEN sqlc.arg(created)::boolean THEN c.created_at ELSE c.updated_at END ASC,c.id ASC
LIMIT sqlc.arg(limit_)::int;

-- name: ConversationNameSource :one
SELECT m.query FROM messages m JOIN conversations c ON c.id=m.conversation_id AND m.app_id=c.app_id
 JOIN apps a ON a.id=c.app_id
WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND c.app_id=sqlc.arg(app)::text::uuid AND c.id=sqlc.arg(conversation)::text::uuid
 AND NOT c.is_deleted AND ((sqlc.arg(actor_role)::text='end-user' AND c.from_source='api' AND c.from_end_user_id=sqlc.arg(actor)::text::uuid AND c.from_account_id IS NULL)
  OR (sqlc.arg(actor_role)::text='account' AND c.from_source='console' AND c.from_account_id=sqlc.arg(actor)::text::uuid AND c.from_end_user_id IS NULL))
 AND ((sqlc.arg(actor_role)::text='end-user' AND m.from_source='api' AND m.from_end_user_id=sqlc.arg(actor)::text::uuid AND m.from_account_id IS NULL)
  OR (sqlc.arg(actor_role)::text='account' AND m.from_source='console' AND m.from_account_id=sqlc.arg(actor)::text::uuid AND m.from_end_user_id IS NULL))
ORDER BY m.created_at,m.id LIMIT 1;

-- name: RenameConversation :one
UPDATE conversations c SET name=sqlc.arg(name_)::text,
 updated_at=CASE WHEN sqlc.arg(automatic)::boolean THEN c.updated_at ELSE clock_timestamp() END
FROM apps a WHERE c.app_id=a.id AND a.tenant_id=sqlc.arg(tenant)::text::uuid AND c.app_id=sqlc.arg(app)::text::uuid AND c.id=sqlc.arg(conversation)::text::uuid
 AND NOT c.is_deleted AND ((sqlc.arg(actor_role)::text='end-user' AND c.from_source='api' AND c.from_end_user_id=sqlc.arg(actor)::text::uuid AND c.from_account_id IS NULL)
  OR (sqlc.arg(actor_role)::text='account' AND c.from_source='console' AND c.from_account_id=sqlc.arg(actor)::text::uuid AND c.from_end_user_id IS NULL))
 AND (NOT sqlc.arg(automatic)::boolean OR c.name=sqlc.arg(expected_name)::text)
RETURNING c.id::text AS id,c.name,c.inputs::text AS inputs,c.status,c.created_at,c.updated_at,c.introduction;

-- name: DeleteOwnedConversation :one
UPDATE conversations c SET is_deleted=true
FROM apps a WHERE c.app_id=a.id AND a.tenant_id=sqlc.arg(tenant)::text::uuid AND c.app_id=sqlc.arg(app)::text::uuid AND c.id=sqlc.arg(conversation)::text::uuid
 AND NOT c.is_deleted AND ((sqlc.arg(actor_role)::text='end-user' AND c.from_source='api' AND c.from_end_user_id=sqlc.arg(actor)::text::uuid AND c.from_account_id IS NULL)
  OR (sqlc.arg(actor_role)::text='account' AND c.from_source='console' AND c.from_account_id=sqlc.arg(actor)::text::uuid AND c.from_end_user_id IS NULL))
RETURNING coalesce(c.agent_workspace_binding_id::text,'')::text AS binding;

-- name: RetireConversationWorkspaces :many
WITH contexts AS (
 SELECT x.id,x.target_kind,x.app_id FROM agent_call_contexts x
 WHERE x.tenant_id=sqlc.arg(tenant)::text::uuid AND x.principal_kind=sqlc.arg(actor_role)::text
  AND x.principal_id=sqlc.arg(actor)::text::uuid
  AND ((x.surface='agent_app' AND x.app_id=sqlc.arg(app)::text::uuid AND x.conversation_id=ANY(sqlc.arg(conversation_ids)::text[]::uuid[]))
   OR EXISTS (
    SELECT 1 FROM agent_calls c JOIN agent_call_parent_runs p ON p.id=c.root_run_id AND p.tenant_id=c.tenant_id
    WHERE c.tenant_id=x.tenant_id AND c.context_id=x.id AND p.id=p.root_run_id
     AND p.surface='agent_app' AND p.parent_call_id IS NULL AND p.app_id=sqlc.arg(app)::text::uuid
     AND p.conversation_id=ANY(sqlc.arg(conversation_ids)::text[]::uuid[])
     AND p.principal_id=x.principal_id AND p.principal_kind=x.principal_kind))
), retired AS (
 UPDATE agent_workspaces w SET status='retired',active_guard=NULL,retired_at=clock_timestamp(),updated_at=clock_timestamp()
 WHERE w.tenant_id=sqlc.arg(tenant)::text::uuid AND w.status='active'
  AND ((w.app_id=sqlc.arg(app)::text::uuid AND w.owner_type='conversation' AND w.owner_id=ANY(sqlc.arg(conversation_ids)::text[]::uuid[]))
   OR EXISTS (SELECT 1 FROM contexts x WHERE x.id=w.owner_id AND (
     (x.target_kind='temporary' AND w.owner_type='agent_call_context' AND w.app_id=x.app_id)
     OR (x.target_kind='dify' AND w.owner_type='conversation'))))
 RETURNING w.id,w.app_id,w.owner_id,w.owner_type
), bindings AS (
 UPDATE agent_workspace_bindings b SET status='retired',retired_at=clock_timestamp(),updated_at=clock_timestamp()
 FROM retired r
 WHERE b.tenant_id=sqlc.arg(tenant)::text::uuid AND b.app_id=r.app_id AND b.workspace_id=r.id AND b.status='active'
 RETURNING b.id,r.owner_id,r.owner_type
)
SELECT b.id::text AS id FROM bindings b WHERE b.owner_type='conversation' AND b.owner_id=ANY(sqlc.arg(conversation_ids)::text[]::uuid[]);

-- name: LockChatflowDebugConversations :many
SELECT c.id::text AS conversation_id
FROM conversations c JOIN apps a ON a.id=c.app_id AND a.tenant_id=sqlc.arg(tenant)::text::uuid
WHERE c.app_id=sqlc.arg(app)::text::uuid AND a.status='normal' AND a.mode='advanced-chat'
 AND c.from_source='console' AND c.from_account_id=sqlc.arg(account)::text::uuid
 AND c.invoke_from='debugger' AND NOT c.is_deleted AND c.id IS DISTINCT FROM nullif(sqlc.arg(current_id)::text,'')::uuid
 AND EXISTS (SELECT 1 FROM agent_workspaces w WHERE w.tenant_id=a.tenant_id AND w.app_id=a.id
  AND w.owner_type='conversation' AND w.owner_id=c.id AND w.status='active')
ORDER BY c.id FOR UPDATE OF c;
