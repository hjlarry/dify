-- name: PublishedConversationAgent :one
WITH selected AS (
 SELECT g.id,g.tenant_id,g.scope,g.source,g.app_id,g.active_config_snapshot_id FROM agents g JOIN apps a ON a.tenant_id=g.tenant_id
 WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.id=sqlc.arg(app)::text::uuid AND a.mode='agent' AND a.status='normal'
   AND ((g.app_id=a.id AND g.scope='roster' AND g.source IN ('agent_app','imported')) OR g.backing_app_id=a.id)
   AND g.status='active' AND g.agent_kind='dify_agent'
 ORDER BY g.created_at DESC,g.id DESC LIMIT 1
)
SELECT g.id::text AS agent_id,s.id::text AS snapshot_id,s.config_snapshot,
       coalesce(s.home_snapshot_id::text,'')::text AS home_id
FROM selected g
LEFT JOIN agent_workspace_bindings b ON b.id=nullif(sqlc.arg(participant)::text,'')::uuid
 AND b.tenant_id=g.tenant_id AND b.app_id=sqlc.arg(app)::text::uuid AND b.agent_id=g.id
 AND b.status='active' AND b.agent_config_version_kind='snapshot'
LEFT JOIN agent_workspaces w ON w.id=b.workspace_id AND w.tenant_id=b.tenant_id AND w.app_id=b.app_id
 AND w.owner_type='conversation' AND w.owner_id=sqlc.arg(conversation)::text::uuid AND w.owner_scope_key='root'
 AND w.status='active' AND w.active_guard=1
JOIN agent_config_snapshots s ON s.tenant_id=g.tenant_id AND s.agent_id=g.id
 AND s.id=CASE WHEN sqlc.arg(participant)::text='' THEN g.active_config_snapshot_id ELSE b.agent_config_version_id END
WHERE g.active_config_snapshot_id IS NOT NULL AND (NOT (g.source='agent_app' OR (g.source='imported' AND g.scope='roster' AND g.app_id IS NOT NULL)) OR EXISTS (
   SELECT 1 FROM agent_config_revisions r WHERE r.tenant_id=g.tenant_id AND r.agent_id=g.id
    AND r.current_snapshot_id=g.active_config_snapshot_id
    AND r.operation IN ('publish_draft','save_current_version','save_new_version','save_new_agent','save_to_roster','restore_version')))
 AND (sqlc.arg(participant)::text='' OR (w.id IS NOT NULL AND b.base_home_snapshot_id IS NOT DISTINCT FROM s.home_snapshot_id))
FOR SHARE OF s;
