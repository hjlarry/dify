-- name: AgentVersionOwner :one
SELECT coalesce(active_config_snapshot_id::text,'')::text AS version_id FROM agents
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(agent)::text::uuid
 AND scope='roster' AND agent_kind='dify_agent' FOR UPDATE;

-- The immutable sequence includes editing baselines and replacement saves.
-- Apply visibility before numbering and apply the requested ID afterwards.
-- name: VisibleAgentVersions :many
WITH visible AS (
 SELECT v.id,v.tenant_id,v.agent_id,v.version,row_number() OVER(ORDER BY v.version) AS ordinal
 FROM agent_config_snapshots v JOIN agents g ON g.id=v.agent_id AND g.tenant_id=v.tenant_id
 WHERE g.tenant_id=sqlc.arg(tenant)::text::uuid AND g.id=sqlc.arg(agent)::text::uuid AND g.scope='roster'
 AND EXISTS(SELECT 1 FROM agent_config_revisions r WHERE r.tenant_id=g.tenant_id AND r.agent_id=g.id
 AND r.current_snapshot_id=v.id AND (
 r.operation IN ('save_new_version','save_to_roster','restore_version')
 OR (g.source='imported' AND r.operation='import_package')
 OR CASE WHEN g.source='agent_app' OR (g.source='imported' AND g.app_id IS NOT NULL)
 THEN r.operation='publish_draft' ELSE r.operation IN ('create_version','save_new_agent') END))
)
SELECT v.id::text AS id,
 json_build_object('id',v.id,'agent_id',v.agent_id,'version',x.ordinal,'display_version',x.ordinal,
 'snapshot_version',v.version,'summary',v.summary,'version_note',v.version_note,'created_by',v.created_by,
 'created_at',floor(extract(epoch FROM v.created_at))::bigint)::text AS summary,
 (CASE WHEN sqlc.arg(version_id)::text='' THEN '' ELSE v.config_snapshot END)::text AS config,
 coalesce(v.home_snapshot_id::text,'')::text AS home
FROM visible x JOIN agent_config_snapshots v ON v.id=x.id AND v.tenant_id=x.tenant_id AND v.agent_id=x.agent_id
WHERE sqlc.arg(version_id)::text='' OR v.id=nullif(sqlc.arg(version_id)::text,'')::uuid
ORDER BY x.ordinal DESC;

-- name: AgentVersionHistory :one
SELECT coalesce(json_agg(json_build_object('id',r.id,'previous_snapshot_id',r.previous_snapshot_id,
 'current_snapshot_id',r.current_snapshot_id,'revision',r.revision,'operation',r.operation,'summary',r.summary,
 'version_note',r.version_note,'created_by',r.created_by,'created_at',floor(extract(epoch FROM r.created_at))::bigint)
 ORDER BY r.revision DESC)::text,'[]')::text AS revisions FROM agent_config_revisions r
WHERE r.tenant_id=sqlc.arg(tenant)::text::uuid AND r.agent_id=sqlc.arg(agent)::text::uuid
 AND r.current_snapshot_id=sqlc.arg(version_id)::text::uuid;

-- name: MarkAgentRestore :exec
UPDATE agents SET updated_by=sqlc.arg(account)::text::uuid,updated_at=clock_timestamp(),
 active_config_is_published=coalesce(active_config_snapshot_id=sqlc.arg(version_id)::text::uuid,false)
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(agent)::text::uuid AND scope='roster';
