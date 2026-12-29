-- name: CallCandidatePage :many
SELECT g.id::text AS id,g.name,v.id::text AS version_id
FROM agents g JOIN agent_config_snapshots v ON v.tenant_id=g.tenant_id AND v.agent_id=g.id AND v.id=g.active_config_snapshot_id
WHERE g.tenant_id=sqlc.arg(tenant)::text::uuid AND g.id::text<>sqlc.arg(parent)::text
 AND g.status='active' AND g.agent_kind='dify_agent' AND g.scope='roster' AND g.active_config_has_model
 AND (sqlc.arg(unrestricted)::boolean OR g.id::text=ANY(sqlc.arg(permitted)::text[]))
 AND strpos(lower(g.name),lower(sqlc.arg(keyword)::text))>0
 AND ((g.source<>'agent_app' AND (g.source<>'imported' OR g.app_id IS NULL)) OR EXISTS(
 SELECT 1 FROM agent_config_revisions r WHERE r.tenant_id=g.tenant_id AND r.agent_id=g.id
 AND r.current_snapshot_id=v.id
 AND r.operation IN ('publish_draft','save_current_version','save_new_version','save_new_agent','save_to_roster','restore_version')))
ORDER BY lower(g.name),g.id LIMIT sqlc.arg(amount)::int OFFSET sqlc.arg(skip_rows)::int;

-- A roster binding follows the active version, whereas inline is pinned.
-- name: NodeComposerSource :one
SELECT coalesce(w.id::text,'')::text AS workflow,coalesce(b.binding_type,'')::text AS binding,
 coalesce(g.id::text,'')::text AS agent,coalesce(v.config_snapshot,'')::text AS config
FROM apps a LEFT JOIN workflows w ON w.tenant_id=a.tenant_id AND w.app_id=a.id AND w.version='draft'
LEFT JOIN workflow_agent_node_bindings b ON b.tenant_id=a.tenant_id AND b.app_id=a.id
 AND b.workflow_id=w.id AND b.workflow_version=w.version AND b.node_id=sqlc.arg(node)
LEFT JOIN agents g ON g.tenant_id=b.tenant_id AND g.id=b.agent_id AND g.status='active' AND g.agent_kind='dify_agent'
 AND ((b.binding_type='roster_agent' AND g.scope='roster') OR (b.binding_type='inline_agent' AND g.scope='workflow_only'
 AND g.app_id=b.app_id AND g.workflow_id=b.workflow_id AND g.workflow_node_id=b.node_id))
LEFT JOIN agent_config_snapshots v ON v.tenant_id=g.tenant_id AND v.agent_id=g.id
 AND v.id=CASE WHEN b.binding_type='roster_agent' THEN g.active_config_snapshot_id ELSE b.current_snapshot_id END
WHERE a.id=sqlc.arg(app)::text::uuid AND a.tenant_id=sqlc.arg(tenant)::text::uuid
 AND a.mode IN ('workflow','advanced-chat') AND a.status='normal';
