-- name: AgentLogApps :many
-- Advertise one filter per source app even if it contains multiple nodes
-- or the Agent is present in several published versions.
SELECT a.id::text AS id,a.name,a.icon_type,a.icon,a.icon_background
FROM apps a WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND (
 a.id=sqlc.arg(app)::text::uuid OR EXISTS(
 SELECT 1 FROM workflow_agent_node_bindings b WHERE b.tenant_id=a.tenant_id
 AND b.app_id=a.id AND b.agent_id=sqlc.arg(agent)::text::uuid))
ORDER BY a.name,a.id;

-- name: AgentLogCallers :many
-- A delegated conversation belongs to this target only when its terminal
-- message matches the recorded call in the same tenant and context.
SELECT g.id::text AS id,g.name,g.icon_type,g.icon,g.icon_background,
 EXISTS(SELECT 1 FROM upload_files f WHERE f.tenant_id=g.tenant_id AND f.id::text=g.icon AND g.icon_type='image') AS owns_icon
FROM agents g
WHERE g.tenant_id=sqlc.arg(tenant)::text::uuid AND g.status='active' AND g.agent_kind='dify_agent' AND g.archived_at IS NULL
 AND (sqlc.arg(unrestricted)::boolean OR g.id=ANY(sqlc.arg(permitted)::text[]::uuid[]))
 AND EXISTS(
 SELECT 1 FROM agent_call_contexts x
 JOIN conversations c ON c.id=x.id AND c.app_id=sqlc.arg(app)::text::uuid AND NOT c.is_deleted
 JOIN agent_calls k ON k.tenant_id=x.tenant_id AND k.context_id=x.id AND k.target_kind=x.target_kind AND k.target_id=x.target_id
 JOIN messages m ON m.id=k.id AND m.app_id=c.app_id AND m.conversation_id=c.id
 WHERE x.tenant_id=g.tenant_id AND x.parent_agent_id=g.id AND x.target_kind='dify'
 AND x.target_id=sqlc.arg(agent)::text::uuid)
ORDER BY g.name,g.id;
