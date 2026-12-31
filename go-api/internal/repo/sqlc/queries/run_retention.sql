-- name: ExpiredRuns :many
SELECT r.id::text AS id,r.app_id::text AS app,r.tenant_id::text AS tenant,r.created_at
FROM workflow_runs r
WHERE r.created_at>=sqlc.arg(start_at)::timestamp AND r.created_at<sqlc.arg(before_at)::timestamp
 AND r.status IN ('succeeded','failed','partial-succeeded','stopped')
 AND (coalesce(cardinality(sqlc.arg(workflow_ids)::text[]),0)=0 OR r.workflow_id=ANY(sqlc.arg(workflow_ids)::text[]::uuid[]))
 AND (r.created_at,r.id)>(sqlc.arg(cursor_at)::timestamp,sqlc.arg(cursor_id)::text::uuid)
ORDER BY r.created_at,r.id LIMIT sqlc.arg(batch)::int;

-- name: LockExpiredRuns :many
SELECT r.id::text AS id
FROM jsonb_to_recordset(sqlc.arg(candidates)::jsonb) AS c(id uuid,app uuid,tenant uuid)
JOIN workflow_runs r ON r.id=c.id AND r.app_id=c.app AND r.tenant_id=c.tenant
WHERE r.created_at>=sqlc.arg(start_at)::timestamp AND r.created_at<sqlc.arg(before_at)::timestamp
 AND r.status IN ('succeeded','failed','partial-succeeded','stopped')
 AND (coalesce(cardinality(sqlc.arg(workflow_ids)::text[]),0)=0 OR r.workflow_id=ANY(sqlc.arg(workflow_ids)::text[]::uuid[]))
 AND NOT EXISTS(SELECT 1 FROM go_app_deletions d WHERE d.app_id=r.app_id)
 AND NOT EXISTS(SELECT 1 FROM apps a WHERE a.id=r.app_id AND a.tenant_id<>r.tenant_id)
 AND NOT EXISTS(SELECT 1 FROM go_workflow_jobs j WHERE j.run_id=r.id
   AND (j.state<>'finished' OR j.tenant_id<>r.tenant_id OR j.app_id<>r.app_id))
ORDER BY r.id FOR UPDATE OF r SKIP LOCKED;

-- A tool node can belong to another app in the same workspace.
-- name: PurgeExpiredRuns :execrows
WITH batch AS (
 SELECT id,tenant_id,app_id,workflow_id FROM workflow_runs WHERE id=ANY(sqlc.arg(ids)::text[]::uuid[])
), offloads AS (
 DELETE FROM workflow_node_execution_offload o USING workflow_node_executions n,batch b
 WHERE o.node_execution_id=n.id AND n.workflow_run_id=b.id AND o.tenant_id=b.tenant_id AND n.tenant_id=b.tenant_id
), nodes AS (
 DELETE FROM workflow_node_executions n USING batch b WHERE n.workflow_run_id=b.id AND n.tenant_id=b.tenant_id
), logs AS (
 DELETE FROM workflow_app_logs l USING batch b WHERE l.workflow_run_id=b.id AND l.tenant_id=b.tenant_id AND l.app_id=b.app_id
), triggers AS (
 DELETE FROM workflow_trigger_logs l USING batch b WHERE l.workflow_run_id=b.id AND l.tenant_id=b.tenant_id AND l.app_id=b.app_id
), reasons AS (
 DELETE FROM workflow_pause_reasons x USING workflow_pauses p,batch b
 WHERE p.workflow_run_id=b.id AND p.workflow_id=b.workflow_id AND x.pause_id=p.id
), pauses AS (
 DELETE FROM workflow_pauses p USING batch b WHERE p.workflow_run_id=b.id AND p.workflow_id=b.workflow_id
), jobs AS (
 DELETE FROM go_workflow_jobs j USING batch b WHERE j.run_id=b.id AND j.state='finished' AND j.tenant_id=b.tenant_id AND j.app_id=b.app_id
)
DELETE FROM workflow_runs WHERE id IN (SELECT id FROM batch);

-- Lock parent conversations before messages, matching chat turn insertion.
-- A separate statement rechecks emptiness after the message batch is removed.
-- name: LockRunConversations :many
SELECT c.id::text AS id FROM conversations c
WHERE NOT c.is_deleted AND EXISTS(
 SELECT 1 FROM workflow_runs r JOIN messages m ON m.workflow_run_id=r.id AND m.app_id=r.app_id
 WHERE r.id=ANY(sqlc.arg(runs)::text[]::uuid[]) AND m.conversation_id=c.id AND m.app_id=c.app_id
)
ORDER BY c.id FOR UPDATE OF c;

-- name: LockRunMessages :many
SELECT m.id::text AS id FROM workflow_runs r JOIN messages m ON m.workflow_run_id=r.id AND m.app_id=r.app_id
WHERE r.id=ANY(sqlc.arg(runs)::text[]::uuid[])
 AND NOT EXISTS(SELECT 1 FROM go_message_tasks t WHERE t.message_id=m.id AND t.expires_at>now())
 AND NOT EXISTS(SELECT 1 FROM go_conversation_deletions d WHERE d.conversation_id=m.conversation_id)
ORDER BY m.id FOR UPDATE OF m;

-- name: DeleteEmptyRunConversations :execrows
WITH empty AS (
 SELECT c.id,c.app_id FROM conversations c
 WHERE c.id=ANY(sqlc.arg(conversations)::text[]::uuid[]) AND NOT c.is_deleted
 AND NOT EXISTS(SELECT 1 FROM messages m WHERE m.conversation_id=c.id)
), vars AS (
 DELETE FROM workflow_conversation_variables v USING empty e WHERE v.conversation_id=e.id AND v.app_id=e.app_id
)
DELETE FROM conversations WHERE id IN (SELECT id FROM empty);
