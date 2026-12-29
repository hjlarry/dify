-- Membership changes hold the workspace row first. Issuance takes this
-- shared lock before reading the same principals and authorization epochs.
-- name: ShareSpaceWorkspace :one
SELECT id::text FROM tenants WHERE id=sqlc.arg(tenant)::text::uuid FOR SHARE;

-- name: LockMembershipSpaces :many
SELECT id::text AS id,coalesce(knowledge_space_id::text,'')::text AS remote,
       knowledge_space_revision,resource_version,owner_account_id::text AS owner
FROM knowledge_fs_control_spaces
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND NOT (
    id=sqlc.arg(anchor)::text::uuid AND provisioning_key=sqlc.arg(provisioning_key)
    AND state='deleted' AND knowledge_space_id IS NULL AND lifecycle_operation_id IS NOT DISTINCT FROM id
)
ORDER BY id FOR UPDATE;

-- name: AdvanceMembershipEpochs :execrows
UPDATE knowledge_fs_authorization_revisions
SET membership_epoch=membership_epoch+1,updated_at=CURRENT_TIMESTAMP
WHERE tenant_id=sqlc.arg(tenant)::text::uuid
 AND control_space_id=ANY(sqlc.arg(controls)::text[]::uuid[])
 AND membership_epoch<9007199254740991;
