-- name: MarkAgentSkillDraft :one
UPDATE agents SET active_config_is_published=false,updated_by=sqlc.arg(account)::text::uuid,
 updated_at=clock_timestamp() AT TIME ZONE 'UTC'
WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id::text=sqlc.arg(agent)::text
RETURNING id::text;

-- name: AgentSkillConfig :one
SELECT coalesce(d.config_snapshot,v.config_snapshot,'{}')::text AS config
FROM agents a
LEFT JOIN agent_config_drafts d ON d.tenant_id=a.tenant_id AND d.agent_id=a.id
 AND d.draft_type='draft' AND d.account_id IS NULL
LEFT JOIN agent_config_snapshots v ON v.tenant_id=a.tenant_id AND v.agent_id=a.id AND v.id=a.active_config_snapshot_id
WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.id=sqlc.arg(agent)::text::uuid;

-- name: SelectedSkills :many
SELECT s.name, (b.id IS NOT NULL)::boolean AS bound
FROM skills s LEFT JOIN agent_skill_bindings b ON b.skill_id=s.id AND b.tenant_id=s.tenant_id
 AND b.agent_id=sqlc.arg(agent)::text::uuid
WHERE s.tenant_id=sqlc.arg(tenant)::text::uuid AND s.id::text=ANY(sqlc.arg(ids)::text[])
ORDER BY s.id FOR SHARE OF s;

-- name: ClearAgentSkills :exec
DELETE FROM agent_skill_bindings WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND agent_id=sqlc.arg(agent)::text::uuid;

-- name: AddAgentSkills :exec
INSERT INTO agent_skill_bindings(id,tenant_id,agent_id,skill_id,priority,created_by)
SELECT gen_random_uuid(),sqlc.arg(tenant)::text::uuid,sqlc.arg(agent)::text::uuid,e.skill_id::uuid,
 e.position_index-1,sqlc.arg(account)::text::uuid
FROM unnest(sqlc.arg(ids)::text[]) WITH ORDINALITY AS e(skill_id,position_index);

-- name: BoundSkills :many
SELECT json_build_object('id',s.id,'priority',b.priority,'name',s.name,'display_name',s.display_name,
 'description',s.description,'icon',s.icon,
 'tags',coalesce((SELECT json_agg(t.name ORDER BY tb.created_at,tb.id)
  FROM tag_bindings tb JOIN tags t ON t.tenant_id=tb.tenant_id AND t.id=tb.tag_id
  WHERE tb.tenant_id=s.tenant_id AND tb.target_id=s.id AND t.type='skill'),'[]'::json),
 'status',CASE WHEN v.id IS NULL OR f.newest IS NULL OR f.newest>v.created_at THEN 'draft' ELSE 'published' END,
 'file_count',f.num,'latest_published_version_id',s.latest_published_version_id,
 'latest_published_at',floor(extract(epoch FROM v.created_at))::bigint,
 'updated_at',floor(extract(epoch FROM s.updated_at))::bigint)::jsonb AS item,
 v.manifest,coalesce(v.archive_tool_file_id::text,'')::text AS archive_id
FROM agent_skill_bindings b
JOIN skills s ON s.tenant_id=b.tenant_id AND s.id=b.skill_id
LEFT JOIN skill_versions v ON v.skill_id=s.id AND v.id=s.latest_published_version_id
CROSS JOIN LATERAL (
 SELECT count(*) AS num,max(updated_at) AS newest FROM skill_draft_files
 WHERE skill_id=s.id AND kind='file'
) f
WHERE b.tenant_id=sqlc.arg(tenant)::text::uuid AND b.agent_id::text=sqlc.arg(agent)::text
ORDER BY b.priority,b.created_at,b.id;

-- name: SkillReferences :many
SELECT a.id::text AS agent_id,a.name,a.icon,a.icon_type,a.icon_background,
       (a.scope='workflow_only' OR a.source='workflow')::boolean AS inline_agent,
       coalesce(n.payload,'{}'::jsonb)::jsonb AS node
FROM agent_skill_bindings b
JOIN agents a ON a.tenant_id=b.tenant_id AND a.id=b.agent_id
LEFT JOIN LATERAL (
 SELECT jsonb_build_object('app_id',w.app_id,'workflow_id',w.workflow_id,'workflow_version',w.workflow_version,
  'workflow_name',p.name,'workflow_icon',p.icon,'workflow_icon_type',p.icon_type,
  'workflow_icon_background',p.icon_background,'node_id',w.node_id) AS payload
 FROM workflow_agent_node_bindings w JOIN apps p ON p.tenant_id=w.tenant_id AND p.id=w.app_id
 WHERE w.tenant_id=b.tenant_id AND w.agent_id=a.id AND w.binding_type IN ('roster_agent','inline_agent')
 ORDER BY p.name,w.node_id,w.id LIMIT 1
) n ON true
WHERE b.tenant_id=sqlc.arg(tenant)::text::uuid AND b.skill_id=sqlc.arg(skill)::text::uuid
ORDER BY a.name,a.id;

-- name: RuntimeAgentSkills :many
-- Snapshot membership is immutable. The bound skill itself always resolves
-- to its most recent published content, even for a Build draft.
WITH owner AS (
 SELECT id,tenant_id,active_config_snapshot_id FROM agents
 WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=sqlc.arg(agent)::text::uuid
), selected AS (
 SELECT b.tenant_id,b.skill_id,b.priority FROM agent_skill_bindings b
 JOIN owner o ON o.tenant_id=b.tenant_id AND o.id=b.agent_id
 WHERE sqlc.arg(draft)::boolean
 UNION ALL
 SELECT b.tenant_id,b.skill_id,b.priority FROM agent_skill_binding_snapshots b
 JOIN owner o ON o.tenant_id=b.tenant_id AND o.id=b.agent_id
 WHERE NOT sqlc.arg(draft)::boolean
 AND b.config_snapshot_id=coalesce(nullif(sqlc.arg(snapshot)::text,'')::uuid,o.active_config_snapshot_id)
)
SELECT s.id::text AS skill_id,s.name,s.display_name,s.description,
 v.manifest,v.archive_size,v.hash_code,f.id::text AS archive_id,b.priority,f.file_key
FROM selected b
JOIN skills s ON s.id=b.skill_id AND s.tenant_id=b.tenant_id
JOIN skill_versions v ON v.id=s.latest_published_version_id AND v.skill_id=s.id
JOIN tool_files f ON f.id=v.archive_tool_file_id AND f.tenant_id=b.tenant_id
ORDER BY s.name,b.priority;
