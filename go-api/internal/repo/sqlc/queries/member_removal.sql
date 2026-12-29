-- name: TransferMemberApps :exec
UPDATE apps SET maintainer=sqlc.arg(owner)::text::uuid, updated_at=CURRENT_TIMESTAMP
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND maintainer=sqlc.arg(member)::text::uuid;

-- name: TransferMemberDatasets :exec
UPDATE datasets SET maintainer=sqlc.arg(owner)::text::uuid, updated_at=CURRENT_TIMESTAMP
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND maintainer=sqlc.arg(member)::text::uuid;

-- name: DeleteWorkspaceMember :execrows
DELETE FROM tenant_account_joins
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND account_id=sqlc.arg(member)::text::uuid
  AND id=sqlc.arg(membership)::text::uuid AND role <> 'owner';

-- name: RevokeSpaceMember :execrows
UPDATE knowledge_fs_control_space_permissions
SET status='revoked',revision=revision+1,revoked_at=CURRENT_TIMESTAMP,
    revoked_by_account_id=sqlc.arg(actor)::text::uuid,updated_at=CURRENT_TIMESTAMP
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND control_space_id=sqlc.arg(control)::text::uuid
  AND account_id=sqlc.arg(member)::text::uuid AND status='active';

-- name: TransferMemberSpace :one
UPDATE knowledge_fs_control_spaces
SET owner_account_id=sqlc.arg(owner)::text::uuid,resource_version=resource_version+1,updated_at=CURRENT_TIMESTAMP
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(control)::text::uuid
  AND owner_account_id=sqlc.arg(member)::text::uuid
RETURNING resource_version;

-- name: EnsureOwnerPermission :exec
INSERT INTO knowledge_fs_control_space_permissions(tenant_id,control_space_id,account_id,role,status,granted_by_account_id)
VALUES(sqlc.arg(tenant)::text::uuid,sqlc.arg(control)::text::uuid,sqlc.arg(owner)::text::uuid,'owner','active',sqlc.arg(actor)::text::uuid)
ON CONFLICT (tenant_id,control_space_id,account_id) DO UPDATE
SET role='owner',status='active',revision=knowledge_fs_control_space_permissions.revision+1,
    revoked_at=NULL,revoked_by_account_id=NULL,updated_at=CURRENT_TIMESTAMP
WHERE knowledge_fs_control_space_permissions.role<>'owner' OR knowledge_fs_control_space_permissions.status<>'active';

-- name: AdvanceMemberSpaceACL :execrows
UPDATE knowledge_fs_authorization_revisions
SET space_acl_epoch=space_acl_epoch+1,updated_at=CURRENT_TIMESTAMP
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND control_space_id=sqlc.arg(control)::text::uuid
  AND space_acl_epoch < 9007199254740991;
