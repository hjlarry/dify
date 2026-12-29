-- name: AgentCallRelease :one
SELECT g.name,coalesce(g.created_by::text,'')::text AS creator,coalesce(g.app_id::text,g.backing_app_id::text,'')::text AS app,
 s.id::text AS version_id,coalesce(s.summary,'')::text AS summary,s.config_snapshot,
 coalesce(s.home_snapshot_id::text,'')::text AS home,
 ARRAY(SELECT b.skill_id::text FROM agent_skill_binding_snapshots b
       WHERE b.tenant_id=g.tenant_id AND b.agent_id=g.id AND b.config_snapshot_id=s.id
       ORDER BY b.priority,b.id)::text[] AS skills
FROM agents g JOIN agent_config_snapshots s ON s.tenant_id=g.tenant_id AND s.agent_id=g.id
 AND s.id=coalesce(nullif(sqlc.arg(pin)::text,'')::uuid,g.active_config_snapshot_id)
WHERE g.id=sqlc.arg(agent)::text::uuid AND g.tenant_id=sqlc.arg(tenant)::text::uuid
 AND g.agent_kind='dify_agent' AND g.scope='roster' AND g.status='active'
 AND (sqlc.arg(pin)::text<>'' OR g.active_config_has_model)
 AND (NOT (g.source='agent_app' OR (g.source='imported' AND g.app_id IS NOT NULL)) OR EXISTS(
   SELECT 1 FROM agent_config_revisions r WHERE r.tenant_id=g.tenant_id AND r.agent_id=g.id AND r.current_snapshot_id=s.id
   AND r.operation IN ('publish_draft','save_current_version','save_new_version','save_new_agent','save_to_roster','restore_version')));
