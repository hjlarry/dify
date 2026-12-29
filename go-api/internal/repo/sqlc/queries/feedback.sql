-- name: LockFeedbackTarget :one
SELECT m.conversation_id::text AS conversation FROM messages m JOIN conversations c ON m.conversation_id=c.id AND m.app_id=c.app_id JOIN apps a ON a.id=c.app_id
WHERE m.id=sqlc.arg(message_id)::text::uuid AND m.app_id=sqlc.arg(app)::text::uuid AND a.tenant_id=sqlc.arg(tenant)::text::uuid
 AND NOT c.is_deleted AND ((sqlc.arg(actor_role)::text='end-user' AND c.from_source='api' AND c.from_end_user_id=sqlc.arg(actor)::text::uuid AND c.from_account_id IS NULL)
  OR (sqlc.arg(actor_role)::text='account' AND c.from_source='console' AND c.from_account_id=sqlc.arg(actor)::text::uuid AND c.from_end_user_id IS NULL))
 AND ((sqlc.arg(actor_role)::text='end-user' AND m.from_source='api' AND m.from_end_user_id=sqlc.arg(actor)::text::uuid AND m.from_account_id IS NULL)
  OR (sqlc.arg(actor_role)::text='account' AND m.from_source='console' AND m.from_account_id=sqlc.arg(actor)::text::uuid AND m.from_end_user_id IS NULL))
FOR UPDATE OF c,m;

-- name: FeedbackBySender :one
SELECT id::text FROM message_feedbacks
WHERE app_id=sqlc.arg(app)::text::uuid AND conversation_id=sqlc.arg(conversation)::text::uuid
 AND message_id=sqlc.arg(message_id)::text::uuid AND from_source=sqlc.arg(source_)::text
 AND (from_source='admin' OR from_end_user_id=sqlc.arg(actor)::text::uuid)
ORDER BY created_at DESC,id DESC LIMIT 1 FOR UPDATE;

-- name: CreateFeedback :exec
INSERT INTO message_feedbacks(app_id,conversation_id,message_id,rating,content,from_source,from_end_user_id,from_account_id)
VALUES(sqlc.arg(app)::text::uuid,sqlc.arg(conversation)::text::uuid,sqlc.arg(message_id)::text::uuid,
 sqlc.arg(rating)::text,sqlc.narg(content)::text,sqlc.arg(source_)::text,
 nullif(sqlc.arg(end_user)::text,'')::uuid,nullif(sqlc.arg(account)::text,'')::uuid);

-- name: ChangeFeedback :execrows
UPDATE message_feedbacks SET rating=sqlc.arg(rating)::text,content=sqlc.narg(content)::text,updated_at=clock_timestamp()
WHERE id=sqlc.arg(id)::text::uuid AND app_id=sqlc.arg(app)::text::uuid AND message_id=sqlc.arg(message_id)::text::uuid;

-- name: RevokeFeedback :execrows
DELETE FROM message_feedbacks WHERE id=sqlc.arg(id)::text::uuid AND app_id=sqlc.arg(app)::text::uuid AND message_id=sqlc.arg(message_id)::text::uuid;

-- name: AppFeedbacks :many
SELECT f.id::text AS id,f.app_id::text AS app_id,f.conversation_id::text AS conversation_id,f.message_id::text AS message_id,
 f.rating,f.content,f.from_source,coalesce(f.from_end_user_id::text,'')::text AS end_user,coalesce(f.from_account_id::text,'')::text AS account,
 f.created_at,f.updated_at
FROM message_feedbacks f JOIN apps a ON a.id=f.app_id
WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.id=sqlc.arg(app)::text::uuid
ORDER BY f.created_at DESC,f.id DESC LIMIT sqlc.arg(limit_)::int OFFSET sqlc.arg(offset_)::bigint;

-- name: LockConsoleFeedbackTarget :one
-- Console annotations are application-wide. Service, Web and Explore
-- feedback continue to use the actor-scoped LockFeedbackTarget.
SELECT m.conversation_id::text AS conversation
FROM messages m JOIN apps a ON a.id=m.app_id
WHERE m.id=sqlc.arg(message_id)::text::uuid AND m.app_id=sqlc.arg(app)::text::uuid
 AND a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.status='normal'
 AND EXISTS(SELECT 1 FROM accounts acc WHERE acc.id=sqlc.arg(account)::text::uuid)
FOR UPDATE OF m;
