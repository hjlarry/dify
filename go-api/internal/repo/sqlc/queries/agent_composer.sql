-- name: AgentComposerHead :one
SELECT json_build_object('id',g.id,'name',g.name,'description',g.description,'role',g.role,
 'icon_type',g.icon_type,'icon',g.icon,'icon_background',g.icon_background,
 'scope',g.scope,'source',g.source,'status',g.status,'app_id',g.app_id,
 'backing_app_id',coalesce(g.backing_app_id,g.app_id),'hidden_app_backed',g.scope='workflow_only' AND g.backing_app_id IS NOT NULL,
 'active_config_snapshot_id',g.active_config_snapshot_id)::text AS identity_doc,
 (CASE WHEN v.id IS NULL THEN 'null' ELSE json_build_object('id',v.id,'version',v.version,
 'display_version',NULL,'snapshot_version',NULL,'summary',NULL,'version_note',v.version_note,'created_by',v.created_by,
 'created_at',floor(extract(epoch FROM v.created_at))::bigint)::text END)::text AS version_doc,
 (g.active_config_snapshot_id IS NOT NULL AND g.active_config_is_published)::boolean AS published,
 coalesce(r.revision::text,'0')::text AS revision,coalesce(r.managed,false)::boolean AS managed
FROM agents g LEFT JOIN agent_config_snapshots v
 ON v.tenant_id=g.tenant_id AND v.agent_id=g.id AND v.id=g.active_config_snapshot_id
LEFT JOIN composer_draft_revisions r ON r.tenant_id=g.tenant_id AND r.scope='agent:'||g.id::text
WHERE g.tenant_id=sqlc.arg(tenant)::text::uuid AND g.id=sqlc.arg(agent)::text::uuid;

-- name: AdvanceComposerRevision :exec
INSERT INTO composer_draft_revisions(tenant_id,scope,revision,managed)
VALUES (sqlc.arg(tenant)::text::uuid,sqlc.arg(scope),sqlc.arg(revision)::text::uuid,sqlc.arg(managed)::boolean)
ON CONFLICT (tenant_id,scope) DO UPDATE
SET revision=excluded.revision,managed=composer_draft_revisions.managed OR excluded.managed;

-- name: ComposerCallTargets :many
SELECT g.id::text AS id FROM agents g JOIN agent_config_snapshots v
 ON g.id=v.agent_id AND g.tenant_id=v.tenant_id AND g.active_config_snapshot_id=v.id
WHERE g.tenant_id=sqlc.arg(tenant)::text::uuid AND g.id=ANY(sqlc.arg(targets)::text[]::uuid[])
 AND g.agent_kind='dify_agent' AND g.status='active' AND g.scope='roster'
 AND ((g.source<>'agent_app' AND (g.source<>'imported' OR g.app_id IS NULL)) OR EXISTS(
 SELECT 1 FROM agent_config_revisions r WHERE r.tenant_id=g.tenant_id AND r.agent_id=g.id
 AND r.current_snapshot_id=v.id
 AND r.operation IN ('publish_draft','save_current_version','save_new_version','save_new_agent','save_to_roster','restore_version')))
ORDER BY g.id;

-- name: SetAgentDraftState :exec
UPDATE agents g SET updated_by=sqlc.arg(account)::text::uuid,updated_at=clock_timestamp(),
 active_config_is_published=sqlc.arg(matches)::boolean AND
 ((g.source<>'agent_app' AND (g.source<>'imported' OR g.app_id IS NULL)) OR EXISTS(
 SELECT 1 FROM agent_config_revisions r WHERE r.tenant_id=g.tenant_id AND r.agent_id=g.id
 AND r.current_snapshot_id=g.active_config_snapshot_id
 AND r.operation IN ('publish_draft','save_current_version','save_new_version','save_new_agent','save_to_roster','restore_version')))
WHERE g.tenant_id=sqlc.arg(tenant)::text::uuid AND g.id=sqlc.arg(agent)::text::uuid;

-- name: ComposerCandidateReceipt :one
SELECT candidate_agent_id::text AS target,candidate_kind,expected_revision,result_revision::text AS revision,applied
FROM composer_candidate_operations
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND scope=sqlc.arg(scope) AND account_id=sqlc.arg(account)::text::uuid
 AND operation_digest=sqlc.arg(digest) FOR UPDATE;

-- name: SaveComposerReceipt :exec
INSERT INTO composer_candidate_operations (tenant_id,scope,account_id,operation_digest,candidate_agent_id,candidate_kind,
 expected_revision,result_revision,applied,created_at)
VALUES(sqlc.arg(tenant)::text::uuid,sqlc.arg(scope),sqlc.arg(account)::text::uuid,sqlc.arg(digest),
 sqlc.arg(target)::text::uuid,sqlc.arg(candidate_kind)::text,sqlc.arg(expected),sqlc.arg(revision)::text::uuid,sqlc.arg(applied),clock_timestamp());

-- name: ComposerDatasets :many
SELECT id::text AS id,name,coalesce(description,'')::text AS description FROM datasets
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=ANY(sqlc.arg(ids)::text[]::uuid[]);
