-- name: StageAppDeletion :exec
WITH stop_runs AS (
 UPDATE workflow_runs SET stop_requested_at=coalesce(stop_requested_at,clock_timestamp()),
   agent_calls_closed_at=coalesce(agent_calls_closed_at,timezone('UTC',clock_timestamp())),
   status=CASE WHEN status='paused' THEN 'scheduled' ELSE status END
 WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid
  AND status IN ('scheduled','running','paused')
), wake AS (
 UPDATE go_workflow_jobs SET state='ready',available_at=clock_timestamp()
 WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid AND state='paused'
), stop_messages AS (
 UPDATE go_message_tasks SET stopping=true WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid
)
INSERT INTO go_app_deletions(tenant_id,app_id) VALUES(sqlc.arg(tenant)::text::uuid,sqlc.arg(app)::text::uuid);

-- Do not reclaim a live app or race the workflow / chat workers as they stop.
-- name: ClaimAppDeletion :one
WITH picked AS (
 SELECT d.app_id,d.tenant_id FROM go_app_deletions d WHERE d.available_at<=clock_timestamp()
 AND NOT EXISTS (SELECT 1 FROM apps a WHERE a.id=d.app_id)
 AND NOT EXISTS (SELECT 1 FROM go_workflow_jobs j WHERE j.tenant_id=d.tenant_id AND j.app_id=d.app_id AND j.state<>'finished')
 AND NOT EXISTS (SELECT 1 FROM go_trigger_deliveries t WHERE t.app_id=d.app_id)
 AND NOT EXISTS (SELECT 1 FROM go_message_tasks t WHERE t.tenant_id=d.tenant_id AND t.app_id=d.app_id AND t.expires_at>clock_timestamp())
 ORDER BY d.available_at,d.app_id LIMIT 1 FOR UPDATE OF d SKIP LOCKED
)
UPDATE go_app_deletions d SET lease=gen_random_uuid(),attempt=d.attempt+1,available_at=clock_timestamp()+interval '2 minutes'
FROM picked p WHERE d.tenant_id=p.tenant_id AND d.app_id=p.app_id
RETURNING d.tenant_id::text AS tenant,d.app_id::text AS app,d.lease::text AS lease,d.attempt;

-- name: LockAppDeletion :one
SELECT d.pending_uploads FROM go_app_deletions d
WHERE d.tenant_id=sqlc.arg(tenant)::text::uuid AND d.app_id=sqlc.arg(app)::text::uuid
 AND d.lease=sqlc.arg(lease)::text::uuid AND d.available_at>clock_timestamp()
 AND NOT EXISTS (SELECT 1 FROM apps a WHERE a.id=d.app_id) FOR UPDATE;

-- name: ReleaseAppDeletion :execrows
UPDATE go_app_deletions SET lease=NULL,available_at=clock_timestamp()+sqlc.arg(delay_seconds)::int*interval '1 second',
 attempt=CASE WHEN sqlc.arg(delay_seconds)::int=0 THEN 0 ELSE attempt END
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid
 AND lease=sqlc.arg(lease)::text::uuid AND available_at>clock_timestamp();

-- name: AppUploadCandidates :many
SELECT u.id::text AS id FROM go_app_deletions d
JOIN end_users e ON e.tenant_id=d.tenant_id AND e.app_id=d.app_id
JOIN upload_files u ON u.tenant_id=d.tenant_id AND u.created_by=e.id
WHERE d.tenant_id=sqlc.arg(tenant)::text::uuid AND d.app_id=sqlc.arg(app)::text::uuid
 AND u.created_by_role IN ('end_user','end-user') AND (d.uploads_after IS NULL OR u.id>d.uploads_after)
ORDER BY u.id LIMIT 100 FOR UPDATE OF u;

-- name: StageAppUploads :execrows
UPDATE go_app_deletions SET uploads_after=sqlc.arg(after_id)::text::uuid, pending_uploads=sqlc.arg(keys)::text[]
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid
 AND lease=sqlc.arg(lease)::text::uuid AND available_at>clock_timestamp() AND cardinality(pending_uploads)=0;

-- name: AcknowledgeAppUploads :execrows
UPDATE go_app_deletions SET pending_uploads='{}'
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid
 AND lease=sqlc.arg(lease)::text::uuid AND available_at>clock_timestamp() AND pending_uploads=sqlc.arg(keys)::text[];

-- Trace objects have no tenant in the prefix. Prove ownership before removing
-- the workflows, runs and users that can identify the tenant.
-- name: AppOwnsTraceFiles :one
SELECT (EXISTS(SELECT 1 FROM workflows w WHERE w.tenant_id=d.tenant_id AND w.app_id=d.app_id)
 OR EXISTS(SELECT 1 FROM workflow_runs w WHERE w.tenant_id=d.tenant_id AND w.app_id=d.app_id)
 OR EXISTS(SELECT 1 FROM end_users e WHERE e.tenant_id=d.tenant_id AND e.app_id=d.app_id))::boolean AS owns
FROM go_app_deletions d
WHERE d.tenant_id=sqlc.arg(tenant)::text::uuid AND d.app_id=sqlc.arg(app)::text::uuid
 AND d.lease=sqlc.arg(lease)::text::uuid AND d.available_at>clock_timestamp()
 AND NOT EXISTS (SELECT 1 FROM apps a WHERE a.id=d.app_id);

-- name: DeleteAppEndUserBatch :execrows
DELETE FROM end_users WHERE id IN (
 SELECT e.id FROM end_users e JOIN go_app_deletions d ON d.tenant_id=e.tenant_id AND d.app_id=e.app_id
 WHERE e.tenant_id=sqlc.arg(tenant)::text::uuid AND e.app_id=sqlc.arg(app)::text::uuid
 AND cardinality(d.pending_uploads)=0 ORDER BY e.id LIMIT 500
);

-- name: FinishAppDeletion :execrows
DELETE FROM go_app_deletions WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid
 AND lease=sqlc.arg(lease)::text::uuid AND available_at>clock_timestamp() AND cardinality(pending_uploads)=0;
