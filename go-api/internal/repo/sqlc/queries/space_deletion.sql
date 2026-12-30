-- name: SpaceDeletionPending :one
SELECT EXISTS(SELECT 1 FROM knowledge_fs_lifecycle_outbox
 WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND control_space_id=sqlc.arg(control)::text::uuid
 AND operation='delete' AND status IN ('pending','retry','processing'))::boolean AS pending;

-- name: StartSpaceDeletion :execrows
WITH removed AS (
 UPDATE knowledge_fs_control_spaces SET state='deleting',lifecycle_operation_id=sqlc.arg(command)::text::uuid,
 resource_version=resource_version+1,last_error_code=NULL,last_error_message=NULL,updated_at=now()
 WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(control)::text::uuid
 AND resource_version=sqlc.arg(version)::bigint AND state IN ('active','provisioning','error','deleting')
 RETURNING tenant_id,id,lifecycle_operation_id,knowledge_space_id,provisioning_key,resource_version,knowledge_space_revision
)
INSERT INTO knowledge_fs_lifecycle_outbox(tenant_id,control_space_id,operation_id,operation,idempotency_key,
 command_payload,expected_control_space_version,expected_knowledge_space_revision)
SELECT tenant_id,id,lifecycle_operation_id,'delete',sqlc.arg(key)::text,
 json_build_object('schema_version',1,'idempotency_key',sqlc.arg(key)::text,'expected_revision',knowledge_space_revision,
 'knowledge_space_id',knowledge_space_id,'provisioning_key',provisioning_key),resource_version,knowledge_space_revision
FROM removed;

-- A key with no bindings is unrestricted. Revoke single-space keys before
-- detaching soft-deleted spaces from the surviving keys.
-- name: RevokeSpaceOnlyKeys :exec
DELETE FROM api_tokens k WHERE k.tenant_id=sqlc.arg(tenant)::text::uuid AND k.type='dataset'
 AND EXISTS(SELECT 1 FROM dataset_api_token_bindings b WHERE b.api_token_id=k.id AND b.control_space_id=sqlc.arg(control)::text::uuid)
 AND NOT EXISTS(SELECT 1 FROM dataset_api_token_bindings b WHERE b.api_token_id=k.id AND b.control_space_id IS DISTINCT FROM sqlc.arg(control)::text::uuid);

-- name: DetachSpaceFromKeys :exec
DELETE FROM dataset_api_token_bindings b USING api_tokens k
WHERE b.api_token_id=k.id AND b.control_space_id=sqlc.arg(control)::text::uuid
 AND k.tenant_id=sqlc.arg(tenant)::text::uuid AND k.type='dataset';
