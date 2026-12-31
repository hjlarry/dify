-- name: LegacyArchiveLogs :many
SELECT id::text AS id,tenant_id::text AS tenant,app_id::text AS app,workflow_id::text AS flow,run_created_at
 FROM workflow_archive_logs WHERE workflow_run_id=sqlc.arg(run)::text::uuid ORDER BY id FOR UPDATE;

-- name: ConsumeLegacyArchiveLogs :execrows
DELETE FROM workflow_archive_logs WHERE workflow_run_id=sqlc.arg(run)::text::uuid
 AND tenant_id=sqlc.arg(tenant)::text::uuid AND app_id=sqlc.arg(app)::text::uuid
 AND workflow_id=sqlc.arg(flow)::text::uuid AND id=ANY(sqlc.arg(ids)::text[]::uuid[]);
