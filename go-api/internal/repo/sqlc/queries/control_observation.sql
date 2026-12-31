-- name: RecordCutoverSmoke :execrows
UPDATE knowledge_fs_workspace_cutover_ledgers SET smoke_results=sqlc.arg(results)::json,
 cas_version=cas_version+1,updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND phase='cutover' AND cas_version=sqlc.arg(version)
 AND cutover_at<=sqlc.arg(stamp)::timestamp AND sqlc.arg(stamp)::timestamp<=(clock_timestamp() AT TIME ZONE 'UTC');

-- name: BeginCutoverObservation :execrows
UPDATE knowledge_fs_workspace_cutover_ledgers SET phase='observing',observation_started_at=sqlc.arg(start_at)::timestamp,
 observation_window_ends_at=sqlc.arg(ends_at)::timestamp,maximum_task_expires_at=sqlc.arg(expires_at)::timestamp,
 cas_version=cas_version+1,updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND phase='cutover' AND cas_version=sqlc.arg(version)
 AND sqlc.arg(ends_at)::timestamp>sqlc.arg(start_at)::timestamp;

-- name: FinishCutoverObservation :execrows
UPDATE knowledge_fs_workspace_cutover_ledgers SET phase='ready_for_cleanup',observation_completed_at=sqlc.arg(observed)::timestamp,
 cas_version=cas_version+1,updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND phase='observing' AND cas_version=sqlc.arg(version)
 AND observation_window_ends_at<=sqlc.arg(observed)::timestamp AND maximum_task_expires_at<=sqlc.arg(observed)::timestamp;

-- name: PauseCutoverTraffic :execrows
-- Rollback stops product traffic only. The legacy ACL must stay read-only
-- and the remote activation receipt remains part of the permanent audit.
UPDATE knowledge_fs_workspace_cutover_ledgers SET phase='frozen',rolled_back_at=sqlc.arg(stamp)::timestamp,
 product_routes_enabled=false,cas_version=cas_version+1,updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND phase IN ('cutover','observing','ready_for_cleanup')
 AND cas_version=sqlc.arg(version) AND irreversible_cleanup_at IS NULL
 AND sqlc.arg(stamp)::timestamp<rollback_cutoff_at AND sqlc.arg(stamp)::timestamp<=(clock_timestamp() AT TIME ZONE 'UTC')
 AND (clock_timestamp() AT TIME ZONE 'UTC')<rollback_cutoff_at;
