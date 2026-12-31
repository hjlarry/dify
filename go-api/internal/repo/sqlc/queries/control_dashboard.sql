-- name: CloseAbsentLegacyIssues :exec
UPDATE knowledge_fs_migration_issues SET status='resolved',resolved_by_account_id=tenant_id,
 resolved_at=sqlc.arg(stamp)::timestamp,updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND ledger_id=sqlc.arg(ledger)::text::uuid
 AND kind IN ('legacy_snapshot_dependency','legacy_foreign_key_dependency') AND status<>'resolved'
 AND NOT (issue_key=ANY(sqlc.arg(active_keys)::text[]));

-- name: ApplyLegacyDashboard :execrows
UPDATE knowledge_fs_workspace_cutover_ledgers SET legacy_dependency_report=sqlc.arg(report)::json,
 legacy_dependency_ready=sqlc.arg(ready),legacy_dependency_checked_at=sqlc.arg(stamp)::timestamp,
 cas_version=cas_version+1,updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND cas_version=sqlc.arg(version);
