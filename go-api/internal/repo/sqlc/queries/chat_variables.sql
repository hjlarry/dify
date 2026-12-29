-- name: ChatVariableCursor :one
SELECT v.created_at FROM workflow_conversation_variables v
JOIN conversations c ON c.id=v.conversation_id AND c.app_id=v.app_id
JOIN apps a ON a.id=c.app_id
WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND c.app_id=sqlc.arg(app)::text::uuid AND c.id=sqlc.arg(conversation)::text::uuid
 AND NOT c.is_deleted AND ((sqlc.arg(actor_role)::text='end-user' AND c.from_source='api' AND c.from_end_user_id=sqlc.arg(actor)::text::uuid AND c.from_account_id IS NULL)
  OR (sqlc.arg(actor_role)::text='account' AND c.from_source='console' AND c.from_account_id=sqlc.arg(actor)::text::uuid AND c.from_end_user_id IS NULL))
 AND v.id=sqlc.arg(variable)::text::uuid AND strpos(lower(v.data::json->>'name'),lower(sqlc.arg(filter_name)::text))>0;

-- name: ChatVariables :many
SELECT v.id::text AS id,v.data,v.created_at,v.updated_at FROM workflow_conversation_variables v
JOIN conversations c ON c.id=v.conversation_id AND c.app_id=v.app_id
JOIN apps a ON a.id=c.app_id
WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND c.app_id=sqlc.arg(app)::text::uuid AND c.id=sqlc.arg(conversation)::text::uuid
 AND NOT c.is_deleted AND ((sqlc.arg(actor_role)::text='end-user' AND c.from_source='api' AND c.from_end_user_id=sqlc.arg(actor)::text::uuid AND c.from_account_id IS NULL)
  OR (sqlc.arg(actor_role)::text='account' AND c.from_source='console' AND c.from_account_id=sqlc.arg(actor)::text::uuid AND c.from_end_user_id IS NULL))
 AND strpos(lower(v.data::json->>'name'),lower(sqlc.arg(filter_name)::text))>0
 AND (sqlc.arg(cursor_id)::text='' OR (v.created_at,v.id)>(sqlc.arg(cursor_time)::timestamp,nullif(sqlc.arg(cursor_id)::text,'')::uuid))
ORDER BY v.created_at,v.id LIMIT sqlc.arg(page_size)::int;

-- name: LockChatVariable :one
SELECT v.data FROM workflow_conversation_variables v
JOIN conversations c ON c.id=v.conversation_id AND c.app_id=v.app_id
JOIN apps a ON a.id=c.app_id
WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND c.app_id=sqlc.arg(app)::text::uuid AND c.id=sqlc.arg(conversation)::text::uuid
 AND NOT c.is_deleted AND ((sqlc.arg(actor_role)::text='end-user' AND c.from_source='api' AND c.from_end_user_id=sqlc.arg(actor)::text::uuid AND c.from_account_id IS NULL)
  OR (sqlc.arg(actor_role)::text='account' AND c.from_source='console' AND c.from_account_id=sqlc.arg(actor)::text::uuid AND c.from_end_user_id IS NULL))
 AND v.id=sqlc.arg(variable)::text::uuid
FOR UPDATE OF c,v;

-- name: ChangeChatVariable :one
UPDATE workflow_conversation_variables SET data=sqlc.arg(payload)::text,updated_at=CURRENT_TIMESTAMP
WHERE app_id=sqlc.arg(app)::text::uuid AND conversation_id=sqlc.arg(conversation)::text::uuid AND id=sqlc.arg(variable)::text::uuid
RETURNING id::text AS id,data,created_at,updated_at;

-- name: ConsoleChatVariables :many
SELECT v.id::text AS id,v.data,v.created_at,v.updated_at
FROM workflow_conversation_variables v JOIN apps a ON a.id=v.app_id
WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.id=sqlc.arg(app)::text::uuid
 AND a.mode='advanced-chat' AND a.status='normal' AND v.conversation_id=sqlc.arg(conversation)::text::uuid
ORDER BY v.created_at,v.id LIMIT 100;
