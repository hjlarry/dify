-- name: AgentPackageOwner :one
SELECT g.name,g.description,g.role,g.icon_type,g.icon,g.icon_background,
 coalesce(g.active_config_snapshot_id::text,'')::text AS active_id,
 (d.id IS NOT NULL)::boolean AS has_draft,
 coalesce(d.config_snapshot,v.config_snapshot,'')::text AS config
FROM agents g
LEFT JOIN agent_config_drafts d ON d.tenant_id=g.tenant_id AND d.agent_id=g.id
 AND d.draft_type='draft' AND d.draft_owner_key='' AND d.account_id IS NULL AND sqlc.arg(latest)::boolean
LEFT JOIN agent_config_snapshots v ON v.tenant_id=g.tenant_id AND v.agent_id=g.id
 AND v.id=g.active_config_snapshot_id AND d.id IS NULL AND sqlc.arg(latest)::boolean
WHERE g.tenant_id=sqlc.arg(tenant)::text::uuid AND g.app_id=sqlc.arg(app)::text::uuid
 AND g.id=sqlc.arg(agent)::text::uuid AND g.status='active' AND g.agent_kind='dify_agent'
 AND g.scope='roster' AND g.source IN ('agent_app','imported');

-- YAML carries metadata only. An empty shared selection falls back to its
-- published bindings. Binary packages use RuntimeAgentSkills instead.
-- name: AgentYAMLSkills :many
WITH draft AS (
 SELECT s.name,s.display_name,s.description,b.priority
 FROM agent_skill_bindings b JOIN skills s ON s.id=b.skill_id AND s.tenant_id=b.tenant_id
 WHERE b.tenant_id=sqlc.arg(tenant)::text::uuid AND b.agent_id=sqlc.arg(agent)::text::uuid AND sqlc.arg(draft)::boolean
)
SELECT * FROM draft
UNION ALL
SELECT s.name,s.display_name,s.description,b.priority
FROM agent_skill_binding_snapshots b JOIN skills s ON s.id=b.skill_id AND s.tenant_id=b.tenant_id
WHERE b.tenant_id=sqlc.arg(tenant)::text::uuid AND b.agent_id=sqlc.arg(agent)::text::uuid
 AND b.config_snapshot_id=nullif(sqlc.arg(snapshot)::text,'')::uuid AND NOT EXISTS(SELECT 1 FROM draft)
ORDER BY priority,name;

-- name: AgentPackageFiles :many
SELECT id::text AS id,key AS storage_key,coalesce(mime_type,'')::text AS mime,extension,false AS tool
FROM upload_files WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=ANY(sqlc.arg(uploads)::text[]::uuid[])
UNION ALL
SELECT id::text,file_key,mimetype,'',true
FROM tool_files WHERE tenant_id=sqlc.arg(tenant)::text::uuid AND id=ANY(sqlc.arg(tools)::text[]::uuid[]);

-- name: WorkflowPackageAgents :many
-- Export the saved binding at this workflow version, even when the author
-- has since created a newer draft or republished the roster Agent.
SELECT b.node_id,b.binding_type,b.node_job_config,g.id::text AS agent_id,
 v.id::text AS snapshot_id,v.config_snapshot,g.name,g.description,g.role,
 g.icon_type,g.icon,g.icon_background
FROM workflow_agent_node_bindings b
JOIN agents g ON g.id=b.agent_id AND g.tenant_id=b.tenant_id AND g.agent_kind='dify_agent'
JOIN agent_config_snapshots v ON v.id=b.current_snapshot_id AND v.agent_id=g.id AND v.tenant_id=g.tenant_id
WHERE b.tenant_id=sqlc.arg(tenant)::text::uuid AND b.app_id=sqlc.arg(app)::text::uuid
 AND b.workflow_id=sqlc.arg(workflow)::text::uuid AND b.workflow_version=sqlc.arg(version)
 AND b.node_id=ANY(sqlc.arg(nodes)::text[])
ORDER BY b.node_id;
