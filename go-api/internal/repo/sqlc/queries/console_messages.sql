-- name: MessageAgentBinding :one
SELECT g.id::text FROM agents g WHERE g.tenant_id=sqlc.arg(tenant)::text::uuid
 AND g.status='active' AND ((g.app_id=sqlc.arg(app)::text::uuid AND g.scope='roster' AND g.source IN ('agent_app','imported'))
    OR (g.backing_app_id=sqlc.arg(app)::text::uuid AND g.scope='workflow_only')) LIMIT 1;

-- name: ConsolePageConversation :one
SELECT c.id::text AS id,
 (SELECT m.created_at FROM messages m WHERE m.app_id=c.app_id AND m.conversation_id=c.id
    AND m.id=nullif(sqlc.arg(cursor_id)::text,'')::uuid) AS cursor_time,
 (SELECT min(m.created_at) FROM messages m WHERE m.app_id=c.app_id AND m.conversation_id=c.id)::timestamp AS oldest
FROM conversations c JOIN apps a ON a.id=c.app_id
WHERE c.app_id=sqlc.arg(app)::text::uuid AND c.id=sqlc.arg(conversation)::text::uuid
 AND a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.status='normal'
 AND (a.mode<>'agent' OR (NOT c.is_deleted AND c.from_source='console'
      AND c.from_account_id=sqlc.arg(account)::text::uuid AND c.from_end_user_id IS NULL));

-- name: ConsoleMessageRows :many
SELECT m.id::text AS id,m.conversation_id::text AS conversation,m.inputs::text AS inputs,m.query,
 m.message::text AS message,m.message_tokens,m.answer,m.answer_tokens,m.provider_response_latency,
 m.from_source,m.from_end_user_id,m.from_account_id,m.workflow_run_id,m.created_at,
 coalesce(m.message_metadata,'{}')::text AS metadata,m.status,m.error,coalesce(m.parent_message_id::text,'')::text AS parent_id
FROM messages m JOIN apps a ON a.id=m.app_id
WHERE m.app_id=sqlc.arg(app)::text::uuid AND a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.status='normal'
 AND ((sqlc.arg(single_id)::text='' AND m.conversation_id=nullif(sqlc.arg(conversation)::text,'')::uuid
      AND (sqlc.narg(cursor_time)::timestamp IS NULL OR m.created_at<sqlc.narg(cursor_time)::timestamp))
   OR (m.id=nullif(sqlc.arg(single_id)::text,'')::uuid AND (NOT sqlc.arg(require_owner)::boolean OR EXISTS(
     SELECT 1 FROM conversations c WHERE c.id=m.conversation_id AND c.app_id=m.app_id AND NOT c.is_deleted
       AND c.from_source='console' AND c.from_account_id=sqlc.arg(account)::text::uuid AND c.from_end_user_id IS NULL))))
ORDER BY m.created_at DESC LIMIT sqlc.arg(fetch_count)::int;

-- name: ConsoleMessageFeedback :many
SELECT f.message_id::text AS message_id,f.rating,f.content,f.from_source,f.from_end_user_id,
 coalesce(a.id::text,'')::text AS account,coalesce(a.name,'')::text AS name,coalesce(a.email,'')::text AS email
FROM message_feedbacks f LEFT JOIN accounts a ON a.id=f.from_account_id
WHERE f.app_id=sqlc.arg(app)::text::uuid AND f.conversation_id=sqlc.arg(conversation)::text::uuid
 AND f.message_id=ANY(sqlc.arg(ids)::text[]::uuid[])
ORDER BY f.created_at,f.id;
