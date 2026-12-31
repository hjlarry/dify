-- A greenfield initialization is only legal with one current owner, no
-- existing spaces, and no unresolved evidence from a prior migration.
-- name: SpaceCutoverOwners :many
SELECT account_id::text AS owner FROM tenant_account_joins
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND role='owner' FOR SHARE;

-- name: SpaceCutoverRecords :many
SELECT id::text AS id,(state='deleted' AND knowledge_space_id IS NULL
 AND lifecycle_operation_id IS NOT DISTINCT FROM id AND provisioning_key=sqlc.arg(provision_key)::text
 AND owner_account_id=sqlc.arg(owner)::text::uuid)::boolean AS anchor
FROM knowledge_fs_control_spaces WHERE tenant_id=sqlc.arg(tenant)::text::uuid LIMIT 2 FOR UPDATE;

-- name: RecordCutoverAnchor :exec
INSERT INTO knowledge_fs_control_spaces(id,tenant_id,owner_account_id,provisioning_key,lifecycle_operation_id,state)
VALUES (sqlc.arg(anchor)::text::uuid,sqlc.arg(tenant)::text::uuid,sqlc.arg(owner)::text::uuid,
 sqlc.arg(provision_key)::text,sqlc.arg(anchor)::text::uuid,'deleted');

-- name: ReadSpaceCutover :one
SELECT l.phase,l.cas_version,
 (l.source_revision_watermark::jsonb=sqlc.arg(watermark)::jsonb
  AND l.applied_revision_watermark::jsonb=sqlc.arg(watermark)::jsonb
  AND l.source_task_watermark=0 AND l.applied_task_watermark=0
  AND (l.final_revision_watermark IS NULL OR l.final_revision_watermark::jsonb=sqlc.arg(watermark)::jsonb)
  AND coalesce(l.final_task_watermark,0)=0
  AND l.rolled_back_at IS NULL
  AND (l.legacy_dependency_report IS NULL OR l.legacy_dependency_report::jsonb='[]'::jsonb)
 )::boolean AS empty_workspace,
 (l.cutover_at IS NULL AND NOT EXISTS (SELECT 1 FROM knowledge_fs_migration_issues m
    WHERE m.tenant_id=l.tenant_id AND m.ledger_id=l.id AND m.status='open')
  AND NOT EXISTS (SELECT 1 FROM knowledge_fs_shadow_authorization_diffs d
    WHERE d.tenant_id=l.tenant_id AND d.ledger_id=l.id AND d.status='open')
  AND NOT EXISTS (SELECT 1 FROM knowledge_fs_migration_quarantine q
    WHERE q.tenant_id=l.tenant_id AND q.ledger_id=l.id AND q.disposition<>'resolved'
     AND q.source_kind IN ('control_space','task','legacy_api_key','orphan_resource')))::boolean AS eligible,
 (l.shadow_completed_at IS NOT NULL)::boolean AS completed,
 (l.shadow_started_at IS NOT NULL AND l.shadow_completed_at IS NOT NULL AND l.shadow_evidence_digest IS NOT NULL
  AND l.shadow_producer='dify-shadow-authorizer' AND l.shadow_completed_by_operator='knowledge-fs-cutover'
  AND l.shadow_completed_by_account_id=sqlc.arg(owner)::text::uuid
  AND l.shadow_traffic_zero AND l.shadow_observation_count=0 AND l.shadow_traffic_zero_evidence IS NOT NULL)::boolean AS attested,
 (l.legacy_dependency_ready AND l.legacy_dependency_checked_at IS NOT NULL)::boolean AS checked,
 (l.final_revision_watermark IS NOT NULL AND l.final_task_watermark IS NOT NULL)::boolean AS final_delta,
 (l.freeze_at IS NOT NULL AND l.remote_freeze_acknowledged_at IS NOT NULL
  AND l.remote_freeze_task_watermark=0 AND l.remote_freeze_control_space_id=sqlc.arg(anchor)::text::uuid
  AND l.remote_freeze_applied<>l.remote_freeze_replayed)::boolean AS frozen,
 coalesce(l.remote_freeze_revision,0)::bigint AS freeze_revision,
 coalesce(l.remote_freeze_id,'')::text AS freeze_id,coalesce(l.remote_freeze_digest,'')::text AS freeze_digest,
 coalesce(l.remote_activation_revision,0)::bigint AS activation_revision
FROM knowledge_fs_workspace_cutover_ledgers l
WHERE l.tenant_id=sqlc.arg(tenant)::text::uuid FOR UPDATE;

-- name: StartEmptyCutover :exec
INSERT INTO knowledge_fs_workspace_cutover_ledgers
 (id,tenant_id,phase,source_revision_watermark,applied_revision_watermark)
VALUES (gen_random_uuid(),sqlc.arg(tenant)::text::uuid,'inventory',sqlc.arg(watermark)::json,sqlc.arg(watermark)::json);

-- The inventory and backfill have no rows. Keep the release's version
-- increments and shadow evidence even when doing the local work atomically.
-- name: AttestEmptyWorkspace :execrows
UPDATE knowledge_fs_workspace_cutover_ledgers
SET phase='shadow',shadow_started_at=coalesce(shadow_started_at,sqlc.arg(stamp)::timestamp),
 shadow_completed_at=sqlc.arg(stamp)::timestamp,shadow_evidence_digest=sqlc.arg(digest)::text,
 shadow_traffic_zero=true,shadow_traffic_zero_evidence=sqlc.arg(evidence)::json,
 shadow_producer='dify-shadow-authorizer',shadow_completed_by_operator='knowledge-fs-cutover',
 shadow_completed_by_account_id=sqlc.arg(owner)::text::uuid,
 cas_version=cas_version+CASE phase WHEN 'inventory' THEN 3 WHEN 'backfill' THEN 2 ELSE 1 END,updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND cas_version=sqlc.arg(version)
 AND phase IN ('inventory','backfill','shadow') AND shadow_completed_at IS NULL AND shadow_observation_count=0;

-- name: ConfirmNoLegacyDependencies :execrows
UPDATE knowledge_fs_workspace_cutover_ledgers SET legacy_dependency_ready=true,
 legacy_dependency_checked_at=clock_timestamp(),legacy_dependency_report='[]'::json,cas_version=cas_version+1,updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND cas_version=sqlc.arg(version)
 AND phase='shadow' AND shadow_completed_at IS NOT NULL;

-- name: ConfirmWorkspaceFreeze :execrows
UPDATE knowledge_fs_workspace_cutover_ledgers
SET phase='frozen',freeze_at=sqlc.arg(stamp)::timestamp,remote_freeze_id=sqlc.arg(freeze_id)::text,
 remote_freeze_revision=sqlc.arg(revision)::bigint,remote_freeze_digest=sqlc.arg(digest)::text,
 remote_freeze_task_watermark=sqlc.arg(tasks)::bigint,remote_freeze_control_space_id=sqlc.arg(anchor)::text::uuid,
 remote_freeze_frozen_at=sqlc.arg(frozen_at)::timestamp,remote_freeze_updated_at=sqlc.arg(remote_updated)::timestamp,
 remote_freeze_acknowledged_at=now(),remote_freeze_applied=sqlc.arg(applied)::boolean,
 remote_freeze_replayed=sqlc.arg(replayed)::boolean,cas_version=cas_version+1,updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND phase='shadow' AND cas_version=sqlc.arg(version);

-- name: RecordCutoverDelta :execrows
UPDATE knowledge_fs_workspace_cutover_ledgers
SET final_revision_watermark=sqlc.arg(final_mark)::json,applied_revision_watermark=sqlc.arg(applied_mark)::json,
 final_task_watermark=sqlc.arg(final_tasks)::bigint,applied_task_watermark=sqlc.arg(applied_tasks)::bigint,
 cas_version=cas_version+1,updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND phase='frozen' AND cas_version=sqlc.arg(version);

-- name: ConfirmWorkspaceActivation :execrows
UPDATE knowledge_fs_workspace_cutover_ledgers
SET phase='cutover',cutover_at=sqlc.arg(stamp)::timestamp,rollback_cutoff_at=sqlc.arg(cutoff)::timestamp,rolled_back_at=NULL,
 product_routes_enabled=true,capability_v2_enabled=true,integrated_mode_enabled=true,legacy_acl_read_only=true,smoke_results=NULL,
 remote_activation_id=sqlc.arg(activation_id)::text,remote_activation_revision=sqlc.arg(revision)::bigint,
 remote_activation_digest=sqlc.arg(digest)::text,remote_activation_control_space_id=sqlc.arg(anchor)::text::uuid,
 remote_activation_activated_at=sqlc.arg(activated_at)::timestamp,remote_activation_updated_at=sqlc.arg(remote_updated)::timestamp,
 remote_activation_acknowledged_at=now(),remote_activation_applied=sqlc.arg(applied)::boolean,
 remote_activation_replayed=sqlc.arg(replayed)::boolean,cas_version=cas_version+1,updated_at=now()
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND phase='frozen' AND cas_version=sqlc.arg(version);
