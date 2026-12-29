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
RETURNING d.tenant_id::text AS tenant,d.app_id::text AS app,d.lease::text AS lease,d.attempt,
 coalesce(d.uploads_after::text,'')::text AS uploads_after;

-- name: LockAppDeletion :one
SELECT d.app_id::text FROM go_app_deletions d
WHERE d.tenant_id=sqlc.arg(tenant)::text::uuid AND d.app_id=sqlc.arg(app)::text::uuid
 AND d.lease=sqlc.arg(lease)::text::uuid AND d.available_at>clock_timestamp()
 AND NOT EXISTS (SELECT 1 FROM apps a WHERE a.id=d.app_id) FOR UPDATE;

-- name: ReleaseAppDeletion :execrows
UPDATE go_app_deletions SET lease=NULL,available_at=clock_timestamp()+sqlc.arg(delay_seconds)::int*interval '1 second',
 uploads_after=nullif(sqlc.arg(after_id)::text,'')::uuid,attempt=CASE WHEN sqlc.arg(delay_seconds)::int=0 THEN 0 ELSE attempt END
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid
 AND lease=sqlc.arg(lease)::text::uuid AND available_at>clock_timestamp();
