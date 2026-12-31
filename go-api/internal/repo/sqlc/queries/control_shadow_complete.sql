-- name: ListShadowEvidence :many
SELECT producer,observed_at,observed_revision,evidence_digest
FROM knowledge_fs_shadow_authorization_observations
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND ledger_id=sqlc.arg(ledger)::text::uuid;

-- name: SealShadowEvidence :execrows
UPDATE knowledge_fs_workspace_cutover_ledgers SET shadow_completed_at=sqlc.arg(stamp)::timestamp,
 shadow_evidence_digest=sqlc.arg(digest)::text,shadow_observation_count=sqlc.arg(total),
 shadow_window_started_at=sqlc.narg(start_at)::timestamp,shadow_window_ended_at=sqlc.narg(end_at)::timestamp,
 shadow_traffic_zero=sqlc.arg(traffic_zero),shadow_traffic_zero_evidence=sqlc.narg(evidence)::json,
 shadow_latest_observed_revision=sqlc.narg(latest)::json,shadow_producer=sqlc.arg(producer)::text,
 shadow_completed_by_operator=sqlc.arg(operator_name)::text,shadow_completed_by_account_id=sqlc.arg(actor)::text::uuid,
 cas_version=cas_version+1,updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND phase='shadow' AND cas_version=sqlc.arg(version)
 AND shadow_completed_at IS NULL;
