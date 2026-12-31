-- name: ReadControlReview :one
SELECT issue_key AS item_key,kind,status,false AS allowed FROM knowledge_fs_migration_issues
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND ledger_id=sqlc.arg(ledger)::text::uuid
 AND NOT sqlc.arg(shadow)::boolean AND issue_key=sqlc.arg(item_key)
UNION ALL
SELECT diff_key,decision,status,dify_allowed FROM knowledge_fs_shadow_authorization_diffs
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND ledger_id=sqlc.arg(ledger)::text::uuid
 AND sqlc.arg(shadow)::boolean AND diff_key=sqlc.arg(item_key);

-- name: ReviewControlIssue :execrows
UPDATE knowledge_fs_migration_issues
SET status=sqlc.arg(next_status),updated_at=now(),
 approved_at=CASE WHEN sqlc.arg(approve)::boolean THEN sqlc.arg(stamp)::timestamp ELSE approved_at END,
 approved_by_account_id=CASE WHEN sqlc.arg(approve)::boolean THEN sqlc.arg(actor)::text::uuid ELSE approved_by_account_id END,
 resolved_at=CASE WHEN sqlc.arg(approve)::boolean THEN resolved_at ELSE sqlc.arg(stamp)::timestamp END,
 resolved_by_account_id=CASE WHEN sqlc.arg(approve)::boolean THEN resolved_by_account_id ELSE sqlc.arg(actor)::text::uuid END
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND ledger_id=sqlc.arg(ledger)::text::uuid
 AND issue_key=sqlc.arg(item_key) AND status=sqlc.arg(prior_status);

-- name: ReviewControlDiff :execrows
UPDATE knowledge_fs_shadow_authorization_diffs
SET status=sqlc.arg(next_status),updated_at=now(),row_version=row_version+1,
 approved_at=CASE WHEN sqlc.arg(approve)::boolean THEN sqlc.arg(stamp)::timestamp ELSE approved_at END,
 approved_by_account_id=CASE WHEN sqlc.arg(approve)::boolean THEN sqlc.arg(actor)::text::uuid ELSE approved_by_account_id END,
 resolved_at=CASE WHEN sqlc.arg(approve)::boolean THEN resolved_at ELSE sqlc.arg(stamp)::timestamp END,
 resolved_by_account_id=CASE WHEN sqlc.arg(approve)::boolean THEN resolved_by_account_id ELSE sqlc.arg(actor)::text::uuid END
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND ledger_id=sqlc.arg(ledger)::text::uuid
 AND diff_key=sqlc.arg(item_key) AND status=sqlc.arg(prior_status);

-- name: StartControlShadow :execrows
UPDATE knowledge_fs_workspace_cutover_ledgers AS l SET phase='shadow',shadow_started_at=sqlc.arg(stamp)::timestamp,
 cas_version=cas_version+1,updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND phase='backfill' AND cas_version=sqlc.arg(version)
 AND NOT EXISTS(SELECT 1 FROM knowledge_fs_migration_issues m
    WHERE m.tenant_id=l.tenant_id AND m.ledger_id=l.id AND m.status='open')
 AND NOT EXISTS(SELECT 1 FROM knowledge_fs_shadow_authorization_diffs d
    WHERE d.tenant_id=l.tenant_id AND d.ledger_id=l.id AND d.status='open');
