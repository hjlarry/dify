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
WITH retired AS (
 UPDATE agent_workspaces w SET status='retired',active_guard=NULL,retired_at=clock_timestamp(),updated_at=clock_timestamp()
 WHERE w.tenant_id=sqlc.arg(tenant)::text::uuid AND w.app_id=sqlc.arg(app)::text::uuid
  AND w.owner_type='conversation' AND w.owner_id=sqlc.arg(conversation)::text::uuid AND w.status='active'
 RETURNING w.id
)
UPDATE agent_workspace_bindings b SET status='retired',retired_at=clock_timestamp(),updated_at=clock_timestamp()
FROM retired r
WHERE b.tenant_id=sqlc.arg(tenant)::text::uuid AND b.app_id=sqlc.arg(app)::text::uuid AND b.workspace_id=r.id AND b.status='active'
RETURNING b.id::text AS id;
