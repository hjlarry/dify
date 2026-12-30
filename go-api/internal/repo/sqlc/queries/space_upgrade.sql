-- Public progress excludes the captured permissions, source credentials
-- and model configuration. Active jobs take priority in discovery.
-- name: UpgradeProgress :many
WITH progress AS (
 SELECT *,row_number() OVER(PARTITION BY old_dataset_id ORDER BY
  (status IN ('queued','running')) DESC, created_at DESC,id DESC) AS position
 FROM knowledge_fs_upgrade_jobs
 WHERE tenant_id=sqlc.arg(tenant)::text::uuid
  AND (sqlc.arg(job)::text='' OR id=NULLIF(sqlc.arg(job)::text,'')::uuid)
  AND (sqlc.arg(recoverable)::boolean AND status IN ('queued','running','failed')
    OR NOT sqlc.arg(recoverable)::boolean AND old_dataset_id=ANY(sqlc.arg(datasets)::text[]::uuid[]))
)
SELECT id::text AS id,old_dataset_id::text AS dataset,COALESCE(new_control_space_id::text,'')::text AS control,
 status,stage,snapshot_at,completed_at,total_documents,completed_documents,total_sources,completed_sources,
 last_error_code,last_error_message
FROM progress WHERE sqlc.arg(recoverable)::boolean OR position=1
ORDER BY created_at DESC,id DESC;
