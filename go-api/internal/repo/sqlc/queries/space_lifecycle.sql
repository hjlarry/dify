-- A fresh lease identity per attempt prevents a late response from
-- acknowledging a command that another process has already recovered.
-- name: ClaimSpaceLifecycle :one
WITH candidate AS (
 SELECT c.id FROM knowledge_fs_lifecycle_outbox c
 WHERE (sqlc.arg(enabled)::boolean OR c.operation<>'provision')
 AND ((c.status IN ('pending','retry') AND (c.next_attempt_at IS NULL OR c.next_attempt_at<=now())
       AND c.lease_owner IS NULL AND c.lease_expires_at IS NULL)
      OR (c.status='processing' AND c.lease_expires_at<=now()))
 ORDER BY coalesce(c.next_attempt_at,c.created_at),c.id
 LIMIT 1 FOR UPDATE SKIP LOCKED
)
UPDATE knowledge_fs_lifecycle_outbox o SET status='processing',lease_owner=sqlc.arg(worker)::text,
 lease_expires_at=now()+sqlc.arg(lease_seconds)::integer*interval '1 second',
 attempt_count=o.attempt_count+1,last_attempt_at=now(),completed_at=NULL,updated_at=now()
FROM candidate WHERE o.id=candidate.id
RETURNING o.id::text AS id,o.tenant_id::text AS tenant,o.control_space_id::text AS control,
 o.operation_id::text AS operation_id,o.idempotency_key,o.operation,o.command_payload,o.command_schema_version,
 o.attempt_count,o.lease_expires_at;

-- name: SpaceLifecycleTarget :one
SELECT c.state,coalesce(c.knowledge_space_id::text,'')::text AS remote,c.knowledge_space_revision,
 c.provisioning_key,coalesce(c.lifecycle_operation_id::text,'')::text AS lifecycle_id,
 coalesce((SELECT d.status FROM knowledge_fs_lifecycle_outbox d WHERE d.tenant_id=c.tenant_id
  AND d.control_space_id=c.id AND d.operation='delete' AND d.operation_id=c.lifecycle_operation_id),'')::text AS deletion_status,
 (EXISTS (SELECT 1 FROM knowledge_fs_lifecycle_outbox p WHERE p.tenant_id=c.tenant_id AND p.control_space_id=c.id
  AND p.operation='provision' AND p.status='pending' AND p.attempt_count=0))::boolean AS untouched
FROM knowledge_fs_control_spaces c
WHERE c.tenant_id=sqlc.arg(tenant)::text::uuid AND c.id=sqlc.arg(control)::text::uuid
FOR UPDATE OF c;

-- name: BindLifecycleSpace :execrows
UPDATE knowledge_fs_control_spaces SET state=sqlc.arg(next_state)::text,knowledge_space_id=sqlc.arg(remote)::text::uuid,
 knowledge_space_revision=sqlc.arg(revision)::bigint,resource_version=resource_version+1,
 last_error_code=NULL,last_error_message=NULL,updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(control)::text::uuid
 AND lifecycle_operation_id=sqlc.arg(command)::text::uuid AND state=sqlc.arg(current_state)::text
 AND (knowledge_space_id IS NULL OR knowledge_space_id=sqlc.arg(remote)::text::uuid)
 AND knowledge_space_revision<=sqlc.arg(revision)::bigint
 AND (sqlc.arg(next_state)::text='deleting' OR deletion_irreversible_at IS NULL);

-- name: MarkSpaceDeletionIrreversible :execrows
UPDATE knowledge_fs_control_spaces SET deletion_irreversible_at=coalesce(deletion_irreversible_at,sqlc.arg(stamp)::timestamp),updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(control)::text::uuid
 AND lifecycle_operation_id=sqlc.arg(command)::text::uuid AND state='deleting';

-- name: FinishSpaceDeletion :execrows
UPDATE knowledge_fs_control_spaces SET state='deleted',resource_version=resource_version+1,
 knowledge_space_revision=greatest(knowledge_space_revision,sqlc.arg(revision)::bigint),
 last_error_code=NULL,last_error_message=NULL,updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(control)::text::uuid
 AND lifecycle_operation_id=sqlc.arg(command)::text::uuid AND state='deleting';

-- When provisioning is disabled, a permanent cleanup may supersede an
-- unattempted command or one confirmed absent in the remote namespace.
-- name: CancelSpaceProvision :execrows
UPDATE knowledge_fs_lifecycle_outbox o SET status='dead_letter',lease_owner=NULL,lease_expires_at=NULL,
 completed_at=coalesce(o.completed_at,now()),last_error_code='SUPERSEDED_BY_DELETE',last_error_message=sqlc.arg(message)::text,updated_at=now()
WHERE o.id=(SELECT p.id FROM knowledge_fs_lifecycle_outbox p WHERE p.tenant_id=sqlc.arg(tenant)::text::uuid
 AND p.control_space_id=sqlc.arg(control)::text::uuid AND p.operation='provision' ORDER BY p.created_at DESC,p.id DESC LIMIT 1)
 AND ((o.status='pending' AND o.attempt_count=0 AND o.lease_owner IS NULL AND o.lease_expires_at IS NULL)
 OR (sqlc.arg(absent)::boolean AND ((o.status IN ('pending','retry','dead_letter') AND o.lease_owner IS NULL AND o.lease_expires_at IS NULL)
 OR (o.status='processing' AND o.lease_expires_at<=now()))));

-- name: CheckSpaceLease :one
SELECT id::text AS id FROM knowledge_fs_lifecycle_outbox
WHERE id=sqlc.arg(job)::text::uuid AND status='processing' AND lease_owner=sqlc.arg(worker)::text
 AND lease_expires_at=sqlc.arg(expires)::timestamp AND lease_expires_at>clock_timestamp()
FOR UPDATE;

-- name: FinishSpaceLifecycle :execrows
UPDATE knowledge_fs_lifecycle_outbox SET lease_owner=NULL,lease_expires_at=NULL,updated_at=now(),
 status=CASE WHEN sqlc.arg(code)::text='' THEN 'succeeded' ELSE 'retry' END,
 next_attempt_at=CASE WHEN sqlc.arg(code)::text='' THEN NULL ELSE now()+sqlc.arg(delay_seconds)::integer*interval '1 second' END,
 completed_at=CASE WHEN sqlc.arg(code)::text='' THEN now() ELSE NULL END,
 last_error_code=nullif(sqlc.arg(code)::text,''),last_error_message=nullif(sqlc.arg(message)::text,'')
WHERE id=sqlc.arg(job)::text::uuid AND status='processing' AND lease_owner=sqlc.arg(worker)::text
 AND lease_expires_at=sqlc.arg(expires)::timestamp AND lease_expires_at>clock_timestamp();
