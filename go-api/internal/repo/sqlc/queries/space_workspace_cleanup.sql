-- name: LockManagedSpaces :many
SELECT id::text AS control,state,resource_version FROM knowledge_fs_control_spaces
WHERE tenant_id=sqlc.arg(tenant)::text::uuid ORDER BY created_at,id FOR UPDATE;

-- name: FindDeletionRequest :one
SELECT control_space_id::text AS control,operation_id::text AS command,operation,idempotency_key,status
FROM knowledge_fs_lifecycle_outbox
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND
 (operation_id=sqlc.arg(command)::text::uuid OR
 (control_space_id=sqlc.arg(control)::text::uuid AND operation='delete' AND status IN ('pending','retry','processing')))
ORDER BY (operation_id=sqlc.arg(command)::text::uuid) DESC,created_at DESC,id DESC
LIMIT 1 FOR UPDATE;

-- name: PurgeSpaceOperations :exec
DELETE FROM knowledge_fs_lifecycle_outbox WHERE tenant_id=sqlc.arg(tenant)::text::uuid;

-- name: PurgeSpaceAudits :exec
DELETE FROM knowledge_fs_capability_issuance_audits WHERE tenant_id=sqlc.arg(tenant)::text::uuid;

-- name: PurgeSpaceReservations :exec
DELETE FROM knowledge_fs_capability_issuance_reservations WHERE tenant_id=sqlc.arg(tenant)::text::uuid;

-- name: PurgeSpaceRevisions :exec
DELETE FROM knowledge_fs_authorization_revisions WHERE tenant_id=sqlc.arg(tenant)::text::uuid;

-- name: PurgeAppSpaces :exec
DELETE FROM app_knowledge_fs_space_joins WHERE tenant_id=sqlc.arg(tenant)::text::uuid;

-- name: PurgeSpaceCredentials :exec
DELETE FROM knowledge_fs_api_credentials WHERE tenant_id=sqlc.arg(tenant)::text::uuid;

-- name: PurgeSpacePolicies :exec
DELETE FROM knowledge_fs_external_access_policies WHERE tenant_id=sqlc.arg(tenant)::text::uuid;

-- name: PurgeSpacePermissions :exec
DELETE FROM knowledge_fs_control_space_permissions WHERE tenant_id=sqlc.arg(tenant)::text::uuid;

-- name: PurgeDeletedSpaces :execrows
DELETE FROM knowledge_fs_control_spaces WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND state='deleted';
