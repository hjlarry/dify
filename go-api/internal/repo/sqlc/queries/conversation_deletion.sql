-- name: EnqueueConversationDeletion :exec
INSERT INTO go_conversation_deletions(tenant_id,app_id,conversation_id)
VALUES(sqlc.arg(tenant)::text::uuid,sqlc.arg(app)::text::uuid,sqlc.arg(conversation)::text::uuid)
ON CONFLICT DO NOTHING;

-- name: RecoverConversationDeletions :execrows
INSERT INTO go_conversation_deletions(tenant_id,app_id,conversation_id)
SELECT a.tenant_id,c.app_id,c.id FROM conversations c JOIN apps a ON a.id=c.app_id
WHERE c.is_deleted IS TRUE
 AND NOT EXISTS(SELECT 1 FROM go_conversation_deletions j WHERE j.conversation_id=c.id)
ORDER BY c.updated_at,c.id LIMIT sqlc.arg(batch)::int
ON CONFLICT DO NOTHING;

-- name: ClaimConversationDeletion :one
WITH next AS (
 SELECT conversation_id FROM go_conversation_deletions WHERE available_at<=now()
 ORDER BY available_at,conversation_id LIMIT 1 FOR UPDATE SKIP LOCKED
)
UPDATE go_conversation_deletions j SET lease=sqlc.arg(token)::text::uuid,
 available_at=now()+interval '5 minutes',attempt=least(j.attempt+1,6)
FROM next n WHERE n.conversation_id=j.conversation_id
RETURNING j.tenant_id::text AS tenant,j.app_id::text AS app,j.conversation_id::text AS conversation;

-- name: LockConversationDeletion :one
SELECT j.object_keys,(j.object_keys IS NOT NULL)::boolean AS detached
FROM go_conversation_deletions j
WHERE j.conversation_id=sqlc.arg(conversation)::text::uuid AND j.lease=sqlc.arg(token)::text::uuid
 AND j.tenant_id=sqlc.arg(tenant)::text::uuid AND j.app_id=sqlc.arg(app)::text::uuid
 AND j.available_at>clock_timestamp()
FOR UPDATE;

-- name: StageConversationObjects :execrows
UPDATE go_conversation_deletions SET object_keys=sqlc.arg(object_keys)::text[]
WHERE conversation_id=sqlc.arg(conversation)::text::uuid AND lease=sqlc.arg(token)::text::uuid;

-- name: RetryConversationDeletion :execrows
UPDATE go_conversation_deletions SET lease=NULL,
 available_at=now()+make_interval(secs=>least(600,30*(1<<greatest(attempt-1,0))))
WHERE conversation_id=sqlc.arg(conversation)::text::uuid AND lease=sqlc.arg(token)::text::uuid;

-- name: FinishConversationDeletion :execrows
DELETE FROM go_conversation_deletions WHERE conversation_id=sqlc.arg(conversation)::text::uuid
 AND lease=sqlc.arg(token)::text::uuid AND object_keys IS NOT NULL;
