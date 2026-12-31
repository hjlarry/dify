-- name: ControlSpaceCounts :many
SELECT state,count(*) AS total,count(deletion_irreversible_at) AS irreversible
FROM knowledge_fs_control_spaces
WHERE (sqlc.arg(tenant)::text='' OR tenant_id=nullif(sqlc.arg(tenant)::text,'')::uuid)
GROUP BY state ORDER BY state;

-- name: FindManagementSpace :many
SELECT id::text AS id,owner_account_id::text AS owner_id,provisioning_key,
       coalesce(knowledge_space_id::text,'')::text AS remote_id
FROM knowledge_fs_control_spaces
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND
 (provisioning_key=sqlc.arg(provision)::text OR knowledge_space_id=sqlc.arg(remote)::text::uuid)
ORDER BY id FOR UPDATE;

-- name: RegisterManagementSpace :one
INSERT INTO knowledge_fs_control_spaces
 (id,tenant_id,owner_account_id,provisioning_key,knowledge_space_id,knowledge_space_revision,state,lifecycle_operation_id)
VALUES(sqlc.arg(control)::text::uuid,sqlc.arg(tenant)::text::uuid,sqlc.arg(owner_id)::text::uuid,sqlc.arg(provision),
 sqlc.arg(remote)::text::uuid,sqlc.arg(revision)::bigint,'active',gen_random_uuid())
RETURNING id::text;

-- name: EnsureManagementOwner :exec
INSERT INTO knowledge_fs_control_space_permissions
 (tenant_id,control_space_id,account_id,role,granted_by_account_id)
VALUES(sqlc.arg(tenant)::text::uuid,sqlc.arg(control)::text::uuid,sqlc.arg(owner_id)::text::uuid,'owner',sqlc.arg(owner_id)::text::uuid)
ON CONFLICT (tenant_id,control_space_id,account_id) DO NOTHING;

-- name: RepairManagementSpace :execrows
UPDATE knowledge_fs_control_spaces SET state='active',resource_version=resource_version+1,
 knowledge_space_id=sqlc.arg(remote)::text::uuid,knowledge_space_revision=sqlc.arg(revision)::bigint,
 lifecycle_operation_id=gen_random_uuid(),last_error_code=NULL,last_error_message=NULL,updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(control)::text::uuid
  AND resource_version=sqlc.arg(version)::bigint AND state IN ('provisioning','error')
  AND deletion_irreversible_at IS NULL AND knowledge_space_revision<=sqlc.arg(revision)::bigint
  AND (knowledge_space_id IS NULL OR knowledge_space_id=sqlc.arg(remote)::text::uuid);
