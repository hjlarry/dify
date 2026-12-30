-- The worker only repairs pending provisioning and interrupted deletion.
-- A missing active space or an unknown remote space does not authorize
-- provisioning, reassignment or deletion of any data.
-- name: FindSpaceRepairs :many
SELECT c.id::text AS control,c.tenant_id::text AS tenant,c.provisioning_key,c.resource_version,c.state,
 coalesce(c.lifecycle_operation_id::text,'')::text AS operation_id
FROM knowledge_fs_control_spaces c
WHERE (c.state='provisioning' AND c.deletion_irreversible_at IS NULL AND c.lifecycle_operation_id IS NOT NULL)
 OR (c.state='deleting' AND NOT EXISTS (
 SELECT 1 FROM knowledge_fs_lifecycle_outbox d
 WHERE d.tenant_id=c.tenant_id AND d.control_space_id=c.id AND d.operation='delete'
 AND d.status IN ('pending','processing','retry')))
ORDER BY c.updated_at,c.id LIMIT sqlc.arg(batch)::integer;

-- name: LockRepairWorkspace :one
SELECT id::text FROM tenants WHERE id=sqlc.arg(tenant)::text::uuid FOR UPDATE;

-- name: LockSpaceRepair :one
SELECT id::text FROM knowledge_fs_control_spaces
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(control)::text::uuid
 AND resource_version=sqlc.arg(version)::bigint AND state=sqlc.arg(state)::text
 AND provisioning_key=sqlc.arg(provision)::text
 AND coalesce(lifecycle_operation_id::text,'')=sqlc.arg(command)::text
FOR UPDATE;

-- name: RestoreDeletionCommand :execrows
UPDATE knowledge_fs_lifecycle_outbox SET status='retry',next_attempt_at=NULL,completed_at=NULL,updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND control_space_id=sqlc.arg(control)::text::uuid
 AND operation_id=nullif(sqlc.arg(command)::text,'')::uuid
 AND operation='delete' AND status='dead_letter' AND lease_owner IS NULL AND lease_expires_at IS NULL;
