-- name: WorkflowArchiveIndex :many
SELECT id::text AS id, year, month, shard, bundle_id, workflow_run_count, row_count,
       archive_bytes, archived_at, COALESCE(deletion_status, '')::text AS deletion_status
FROM workflow_run_archive_bundles
WHERE tenant_id=sqlc.arg(tenant)::text::uuid
  AND (sqlc.arg(archive_year)::int=0 OR (year=sqlc.arg(archive_year) AND month=sqlc.arg(archive_month)::int))
ORDER BY year DESC, month DESC, shard, bundle_id;

-- name: RequestArchiveDeletion :many
-- Serialize against monthly maintenance in the same stable ID order.
WITH locked AS MATERIALIZED (
    SELECT id FROM workflow_run_archive_bundles
    WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND year=sqlc.arg(archive_year)::int AND month=sqlc.arg(archive_month)::int
    ORDER BY id FOR UPDATE
)
UPDATE workflow_run_archive_bundles w
SET deletion_status=CASE WHEN w.deletion_status='processing' THEN 'processing' ELSE 'pending' END,
    updated_at=CURRENT_TIMESTAMP
FROM locked WHERE w.id=locked.id
RETURNING w.deletion_status::text AS status;

-- name: PendingArchiveDeletions :many
SELECT tenant_id::text AS tenant, year, month
FROM workflow_run_archive_bundles
WHERE deletion_status IN ('pending','processing')
GROUP BY tenant_id,year,month
ORDER BY min(updated_at),tenant_id,year,month
LIMIT 32;

-- name: ClaimArchiveDeletion :many
WITH locked AS MATERIALIZED (
    SELECT id FROM workflow_run_archive_bundles
    WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND year=sqlc.arg(archive_year)::int AND month=sqlc.arg(archive_month)::int
      AND deletion_status IN ('pending','processing')
    ORDER BY id FOR UPDATE
)
UPDATE workflow_run_archive_bundles w
SET deletion_status='processing', updated_at=CURRENT_TIMESTAMP
FROM locked WHERE w.id=locked.id
RETURNING w.id::text AS id, w.shard, w.bundle_id;

-- name: DeleteArchiveCatalog :execrows
DELETE FROM workflow_run_archive_bundles
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND year=sqlc.arg(archive_year)::int AND month=sqlc.arg(archive_month)::int
 AND id=ANY(sqlc.arg(catalog_ids)::text[]::uuid[]) AND deletion_status='processing';

-- name: FailArchiveDeletion :execrows
UPDATE workflow_run_archive_bundles SET deletion_status='failed',updated_at=CURRENT_TIMESTAMP
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND year=sqlc.arg(archive_year)::int AND month=sqlc.arg(archive_month)::int
 AND id=ANY(sqlc.arg(catalog_ids)::text[]::uuid[]) AND deletion_status='processing';
