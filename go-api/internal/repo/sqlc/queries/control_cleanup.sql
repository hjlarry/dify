-- name: CleanupAuthorizationStatus :one
SELECT to_jsonb(a) AS evidence,l.irreversible_cleanup_at FROM knowledge_fs_cleanup_authorizations a
JOIN knowledge_fs_workspace_cutover_ledgers l ON l.id=a.ledger_id AND l.tenant_id=a.tenant_id
WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.request_id=sqlc.arg(request)::text::uuid;

-- name: LockCleanupAuthorization :one
SELECT * FROM knowledge_fs_cleanup_authorizations
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND ledger_id=sqlc.arg(ledger)::text::uuid
 AND request_id=sqlc.arg(request)::text::uuid FOR UPDATE;

-- name: LoadCleanupCohort :many
SELECT sqlc.embed(l),
 EXISTS(SELECT 1 FROM knowledge_fs_migration_issues m
   WHERE m.tenant_id=l.tenant_id AND m.ledger_id=l.id AND m.status='open')::boolean AS open_issues,
 EXISTS(SELECT 1 FROM knowledge_fs_shadow_authorization_diffs d
   WHERE d.tenant_id=l.tenant_id AND d.ledger_id=l.id AND d.status='open')::boolean AS open_diffs
FROM knowledge_fs_workspace_cutover_ledgers l ORDER BY l.tenant_id;

-- name: AdvanceCleanupLedger :execrows
UPDATE knowledge_fs_workspace_cutover_ledgers SET cas_version=cas_version+1,updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND phase='ready_for_cleanup' AND cas_version=sqlc.arg(version);

-- name: RequestControlCleanup :exec
INSERT INTO knowledge_fs_cleanup_authorizations
 (tenant_id,ledger_id,request_id,plan_schema_version,plan_digest,targets,readiness_evidence,requested_by_account_id,requested_at,readiness_ledger_cas_version)
VALUES (sqlc.arg(tenant)::text::uuid,sqlc.arg(ledger)::text::uuid,sqlc.arg(request)::text::uuid,
 sqlc.arg(schema_version),sqlc.arg(digest),sqlc.arg(targets)::json,sqlc.arg(evidence)::json,
 sqlc.arg(actor)::text::uuid,sqlc.arg(stamp)::timestamp,sqlc.arg(version));

-- name: ApproveControlCleanup :execrows
UPDATE knowledge_fs_cleanup_authorizations SET status='approved',approved_by_account_id=sqlc.arg(actor)::text::uuid,
 approved_at=sqlc.arg(stamp)::timestamp,approval_expires_at=sqlc.arg(expires_at)::timestamp,approved_ledger_cas_version=sqlc.arg(version)::bigint,
 row_version=row_version+1,updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND ledger_id=sqlc.arg(ledger)::text::uuid AND request_id=sqlc.arg(request)::text::uuid
 AND status='requested' AND row_version=sqlc.arg(prior);

-- name: LockCleanupCohort :exec
-- Hold membership of the reviewed set stable between the last scan and
-- the irreversible transition. Ordinary SELECTs remain available.
LOCK TABLE knowledge_fs_workspace_cutover_ledgers IN EXCLUSIVE MODE;

-- name: FenceCleanupCohort :execrows
UPDATE knowledge_fs_workspace_cutover_ledgers
SET irreversible_cleanup_at=sqlc.arg(stamp)::timestamp,cas_version=cas_version+1,updated_at=now()
WHERE tenant_id=ANY(sqlc.arg(tenants)::text[]::uuid[])
 AND phase='ready_for_cleanup' AND irreversible_cleanup_at IS NULL;

-- name: StartControlCleanup :execrows
UPDATE knowledge_fs_cleanup_authorizations SET status='started',started_by_account_id=sqlc.arg(actor)::text::uuid,
 started_at=sqlc.arg(stamp)::timestamp,started_ledger_cas_version=sqlc.arg(version)::bigint,
 row_version=row_version+1,updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND ledger_id=sqlc.arg(ledger)::text::uuid AND request_id=sqlc.arg(request)::text::uuid
 AND status='approved' AND row_version=sqlc.arg(prior) AND approval_expires_at>(clock_timestamp() AT TIME ZONE 'UTC');

-- name: CompleteControlCleanup :execrows
UPDATE knowledge_fs_cleanup_authorizations SET status='completed',completed_by_account_id=sqlc.arg(actor)::text::uuid,
 completed_at=sqlc.arg(stamp)::timestamp,completed_ledger_cas_version=sqlc.arg(version)::bigint,
 completion_evidence=sqlc.arg(evidence)::json,row_version=row_version+1,updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND ledger_id=sqlc.arg(ledger)::text::uuid AND request_id=sqlc.arg(request)::text::uuid
 AND status='started' AND row_version=sqlc.arg(prior);
