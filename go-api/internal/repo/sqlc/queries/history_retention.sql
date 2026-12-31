-- name: ExpiredMessages :many
SELECT m.id::text AS id,m.app_id::text AS app,a.tenant_id::text AS tenant,m.created_at
FROM messages m JOIN apps a ON a.id=m.app_id
WHERE m.created_at>=sqlc.arg(start_at)::timestamp AND m.created_at<sqlc.arg(before_at)::timestamp
 AND (m.created_at,m.id)>(sqlc.arg(cursor_at)::timestamp,sqlc.arg(cursor_id)::text::uuid)
ORDER BY m.created_at,m.id LIMIT sqlc.arg(batch)::int;

-- name: LockExpiredMessages :many
SELECT m.id::text AS id
FROM jsonb_to_recordset(sqlc.arg(candidates)::jsonb) AS c(id uuid,app uuid,tenant uuid)
JOIN messages m ON m.id=c.id AND m.app_id=c.app
JOIN apps a ON a.id=m.app_id AND a.tenant_id=c.tenant
WHERE m.created_at>=sqlc.arg(start_at)::timestamp AND m.created_at<sqlc.arg(before_at)::timestamp
 AND NOT EXISTS(SELECT 1 FROM go_message_tasks t WHERE t.message_id=m.id AND t.expires_at>now())
 AND NOT EXISTS(SELECT 1 FROM workflow_runs r WHERE r.id=m.workflow_run_id AND r.status IN ('scheduled','running','paused'))
 AND NOT EXISTS(SELECT FROM go_workflow_jobs j WHERE j.run_id=m.workflow_run_id AND (j.state<>'finished' OR j.effect_pending))
 AND NOT EXISTS(SELECT FROM agent_calls k WHERE k.id=m.id AND k.terminal_at IS NULL)
 AND NOT EXISTS(SELECT FROM go_conversation_deletions d WHERE d.conversation_id=m.conversation_id)
ORDER BY m.id FOR UPDATE OF m SKIP LOCKED FOR SHARE OF a SKIP LOCKED;

-- name: PurgeExpiredMessages :execrows
WITH batch AS (
 SELECT unnest(sqlc.arg(ids)::text[]::uuid[]) AS id
), tasks AS (
 DELETE FROM go_message_tasks WHERE message_id IN (SELECT id FROM batch)
), feedback AS (
 DELETE FROM message_feedbacks WHERE message_id IN (SELECT id FROM batch)
), chains AS (
 DELETE FROM message_chains WHERE message_id IN (SELECT id FROM batch)
), thoughts AS (
 DELETE FROM message_agent_thoughts WHERE message_id IN (SELECT id FROM batch)
), files AS (
 DELETE FROM message_files WHERE message_id IN (SELECT id FROM batch)
), retrieval AS (
 DELETE FROM dataset_retriever_resources WHERE message_id IN (SELECT id FROM batch)
)
DELETE FROM messages WHERE id IN (SELECT id FROM batch);
