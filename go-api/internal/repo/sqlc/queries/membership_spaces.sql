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

-- name: PrincipalSpaceGrants :many
SELECT a.claims_summary AS summary,''::text AS reservation,coalesce(a.claims_summary->>'subject','')::text AS principal,
  0::int AS priority,a.created_at,a.id::text AS audit_id
FROM knowledge_fs_capability_issuance_audits a
WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.control_space_id=sqlc.arg(control)::text::uuid
 AND a.claims_summary->>'caller_kind'=sqlc.arg(channel)::text
 AND (cardinality(sqlc.arg(subjects)::text[])=0 OR a.claims_summary->>'subject'=ANY(sqlc.arg(subjects)::text[]))
UNION ALL
SELECT r.request_summary,r.grant_id::text,r.subject,1::int,r.created_at,r.id::text
FROM knowledge_fs_capability_issuance_reservations r
WHERE r.tenant_id=sqlc.arg(tenant)::text::uuid AND r.control_space_id=sqlc.arg(control)::text::uuid
 AND r.caller_kind=sqlc.arg(channel)::text
 AND (cardinality(sqlc.arg(subjects)::text[])=0 OR r.subject=ANY(sqlc.arg(subjects)::text[]))
ORDER BY priority,created_at,audit_id;

-- name: ReserveSpaceRevokes :one
UPDATE knowledge_fs_authorization_revisions
SET revoke_sequence=revoke_sequence+sqlc.arg(amount)::bigint,updated_at=CURRENT_TIMESTAMP
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND control_space_id=sqlc.arg(control)::text::uuid
RETURNING revoke_sequence;

-- name: QueueSpaceRevokes :execrows
INSERT INTO knowledge_fs_lifecycle_outbox(tenant_id,control_space_id,operation_id,idempotency_key,operation,
  command_payload,expected_control_space_version,expected_knowledge_space_revision)
SELECT sqlc.arg(tenant)::text::uuid,sqlc.arg(control)::text::uuid,(entry.payload->>'event_id')::uuid,
 entry.payload->>'idempotency_key','revoke',entry.payload,sqlc.arg(version)::bigint,sqlc.arg(revision)::bigint
FROM json_array_elements(sqlc.arg(commands)::json) AS entry(payload);
