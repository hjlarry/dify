-- name: ControlSpaceCounts :many
SELECT state,count(*) AS total,count(deletion_irreversible_at) AS irreversible
FROM knowledge_fs_control_spaces
WHERE (sqlc.arg(tenant)::text='' OR tenant_id=nullif(sqlc.arg(tenant)::text,'')::uuid)
GROUP BY state ORDER BY state;

-- name: FindManagementSpace :many
SELECT id::text AS id,owner_account_id::text AS owner_id,provisioning_key,knowledge_space_revision,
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

-- name: ManagementInventory :many
-- Limit the local candidates, but include *all* provisioning keys in the
-- selected workspaces before determining whether a remote space is orphaned.
WITH candidates AS MATERIALIZED (
 SELECT id,tenant_id,row_number() OVER (
    ORDER BY CASE WHEN state IN ('provisioning','deleting','error') THEN 0 ELSE 1 END,updated_at,id) AS pos
 FROM knowledge_fs_control_spaces WHERE state<>'deleted'
 ORDER BY pos LIMIT sqlc.arg(sample_size)::integer
)
SELECT c.tenant_id::text AS tenant,c.id::text AS control,c.provisioning_key,
       (c.knowledge_space_id IS NOT NULL)::boolean AS registered,
       (s.id IS NOT NULL)::boolean AS sampled
FROM knowledge_fs_control_spaces c LEFT JOIN candidates s ON s.id=c.id
WHERE c.state<>'deleted' AND c.tenant_id IN (SELECT t.tenant_id FROM candidates t)
ORDER BY c.tenant_id,s.pos NULLS LAST,c.id;
