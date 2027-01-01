-- name: PublicationTargets :many
-- Classify all direct references in a single snapshot. A missing tenant
-- target is a confirmed deletion, distinct from a failed catalog read.
SELECT g.id::text AS id,g.name,coalesce(g.created_by::text,'')::text AS creator,coalesce(r.id::text,v.id::text,'')::text AS version_id,
 (CASE WHEN g.agent_kind='external_a2a' THEN 'external' ELSE 'dify' END)::text AS kind,
 r.agent_card,coalesce(v.version,0)::int AS version,
 coalesce(v.summary,'')::text AS summary,
 ARRAY(SELECT b.skill_id::text FROM agent_skill_binding_snapshots b
   WHERE sqlc.arg(with_card)::boolean AND b.tenant_id=g.tenant_id AND b.agent_id=g.id AND b.config_snapshot_id=v.id
   ORDER BY b.priority,b.created_at,b.id)::text[] AS skills,
 (CASE WHEN g.scope<>'roster' OR g.agent_kind NOT IN ('dify_agent','external_a2a') THEN 'check_incomplete'
 WHEN g.status<>'active' OR h.deleted_at IS NOT NULL THEN 'deleted'
 WHEN g.agent_kind='external_a2a' THEN CASE
  WHEN NOT h.enabled THEN 'disabled'
  WHEN r.id IS NULL OR r.secret_cleared_at IS NOT NULL OR (r.auth_type<>'none' AND r.credential_ciphertext IS NULL) THEN 'not_connected'
  ELSE '' END
 WHEN NOT g.active_config_has_model OR v.id IS NULL THEN 'unpublished'
 WHEN (g.source='agent_app' OR (g.source='imported' AND g.app_id IS NOT NULL)) AND NOT EXISTS(
 SELECT 1 FROM agent_config_revisions r WHERE r.tenant_id=g.tenant_id AND r.agent_id=g.id
 AND r.current_snapshot_id=v.id
 AND r.operation IN ('publish_draft','save_current_version','save_new_version','save_new_agent','save_to_roster','restore_version'))
 THEN 'unpublished' ELSE '' END)::text AS reason,coalesce(v.config_snapshot,'')::text AS config
FROM agents g LEFT JOIN agent_config_snapshots v
 ON v.tenant_id=g.tenant_id AND v.agent_id=g.id AND v.id=g.active_config_snapshot_id
LEFT JOIN external_agent_heads h ON g.agent_kind='external_a2a' AND h.tenant_id=g.tenant_id AND h.agent_id=g.id
LEFT JOIN external_agent_connection_revisions r ON r.tenant_id=g.tenant_id AND r.agent_id=g.id AND r.id=h.active_connection_revision_id
WHERE g.tenant_id=sqlc.arg(tenant)::text::uuid AND g.id=ANY(sqlc.arg(targets)::text[]::uuid[]);

-- Snapshot allocation is serialized by the parent Agent lock.
-- name: CreateComposerVersion :one
INSERT INTO agent_config_snapshots AS v (tenant_id,agent_id,version,config_snapshot,summary,version_note,home_snapshot_id,created_by)
SELECT g.tenant_id,g.id,1+coalesce((SELECT max(b.version) FROM agent_config_snapshots b
 WHERE b.tenant_id=g.tenant_id AND b.agent_id=g.id),0),sqlc.arg(config)::text,CASE WHEN sqlc.arg(with_summary)::boolean THEN nullif(g.description,'') END,sqlc.narg(note)::text,
 nullif(sqlc.arg(home)::text,'')::uuid,sqlc.arg(actor)::text::uuid
FROM agents g WHERE g.tenant_id=sqlc.arg(tenant)::text::uuid AND g.id=sqlc.arg(agent)::text::uuid
RETURNING v.id::text AS id,json_build_object('id',v.id,'version',v.version,'version_note',v.version_note,
 'created_by',v.created_by,'created_at',floor(extract(epoch FROM v.created_at))::bigint)::text AS doc;

-- name: RecordAgentPublication :execrows
INSERT INTO agent_config_revisions(tenant_id,agent_id,previous_snapshot_id,current_snapshot_id,revision,operation,version_note,created_by)
SELECT g.tenant_id,g.id,nullif(sqlc.arg(previous)::text,'')::uuid,v.id,
 1+coalesce((SELECT max(b.revision) FROM agent_config_revisions b WHERE b.tenant_id=g.tenant_id AND b.agent_id=g.id),0),
 sqlc.arg(operation)::text,v.version_note,v.created_by
FROM agents g JOIN agent_config_snapshots v ON v.tenant_id=g.tenant_id AND v.agent_id=g.id AND v.id=sqlc.arg(version_id)::text::uuid
WHERE g.tenant_id=sqlc.arg(tenant)::text::uuid AND g.id=sqlc.arg(agent)::text::uuid;

-- name: SnapshotAgentSkills :exec
INSERT INTO agent_skill_binding_snapshots(id,tenant_id,agent_id,config_snapshot_id,skill_id,priority,created_by)
SELECT gen_random_uuid(),b.tenant_id,b.agent_id,sqlc.arg(version_id)::text::uuid,b.skill_id,b.priority,sqlc.arg(actor)::text::uuid
FROM agent_skill_bindings b WHERE b.tenant_id=sqlc.arg(tenant)::text::uuid AND b.agent_id=sqlc.arg(agent)::text::uuid
ORDER BY b.priority,b.created_at,b.id;

-- name: ActivateAgentPublication :execrows
UPDATE agents SET active_config_snapshot_id=sqlc.arg(version_id)::text::uuid,
 active_config_has_model=sqlc.arg(has_model)::boolean,active_config_is_published=true,updated_by=sqlc.arg(actor)::text::uuid,
 updated_at=clock_timestamp() AT TIME ZONE 'UTC'
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(agent)::text::uuid;

-- name: EnablePublishedAgentApp :execrows
UPDATE apps SET enable_site=true,enable_api=true,updated_by=sqlc.arg(actor)::text::uuid,
 updated_at=clock_timestamp() AT TIME ZONE 'UTC'
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(app)::text::uuid;

-- name: AgentSkillCopySource :many
-- Missing historical rows on older installations fall back to the live list.
WITH frozen AS (
 SELECT skill_id,priority,created_at,id FROM agent_skill_binding_snapshots
 WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND agent_id=sqlc.arg(agent)::text::uuid
 AND config_snapshot_id=nullif(sqlc.arg(version_id)::text,'')::uuid
), selected AS (
 SELECT * FROM frozen
 UNION ALL
 SELECT skill_id,priority,created_at,id FROM agent_skill_bindings
 WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND agent_id=sqlc.arg(agent)::text::uuid
 AND NOT EXISTS (SELECT 1 FROM frozen)
)
SELECT skill_id::text AS skill FROM selected ORDER BY priority,created_at,id;
