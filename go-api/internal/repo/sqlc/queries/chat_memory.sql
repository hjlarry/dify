-- name: ChatMemory :many
-- Anchor the window at this invocation so delayed jobs cannot see later turns.
SELECT m.id::text AS id,coalesce(m.parent_message_id::text,'')::text AS parent_id,m.query,m.answer
FROM messages m JOIN conversations c ON m.conversation_id=c.id AND m.app_id=c.app_id JOIN apps a ON a.id=c.app_id
 JOIN messages root ON root.app_id=c.app_id AND root.conversation_id=c.id AND root.id=sqlc.arg(message_id)::text::uuid
WHERE m.app_id=sqlc.arg(app)::text::uuid AND a.tenant_id=sqlc.arg(tenant)::text::uuid
 AND NOT c.is_deleted AND ((sqlc.arg(actor_role)::text='end-user' AND c.from_source='api' AND c.from_end_user_id=sqlc.arg(actor)::text::uuid AND c.from_account_id IS NULL)
  OR (sqlc.arg(actor_role)::text='account' AND c.from_source='console' AND c.from_account_id=sqlc.arg(actor)::text::uuid AND c.from_end_user_id IS NULL))
 AND ((sqlc.arg(actor_role)::text='end-user' AND m.from_source='api' AND m.from_end_user_id=sqlc.arg(actor)::text::uuid AND m.from_account_id IS NULL)
  OR (sqlc.arg(actor_role)::text='account' AND m.from_source='console' AND m.from_account_id=sqlc.arg(actor)::text::uuid AND m.from_end_user_id IS NULL))
 AND ((sqlc.arg(actor_role)::text='end-user' AND root.from_source='api' AND root.from_end_user_id=sqlc.arg(actor)::text::uuid AND root.from_account_id IS NULL)
  OR (sqlc.arg(actor_role)::text='account' AND root.from_source='console' AND root.from_account_id=sqlc.arg(actor)::text::uuid AND root.from_end_user_id IS NULL))
 AND c.id=sqlc.arg(conversation)::text::uuid AND (m.created_at,m.id)<=(root.created_at,root.id)
ORDER BY m.created_at DESC,m.id DESC LIMIT sqlc.arg(window_size)::int;
