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

-- name: AgentCallActor :one
-- Follow only a real native dispatch in this principal's tree. A child app
-- cannot turn its caller's EndUser into an independent identity of its own.
WITH RECURSIVE lineage AS (
 SELECT p.id,p.app_id,p.parent_call_id,p.parent_agent_id,p.conversation_id,p.config->>'configuration_id' AS snapshot,p.config->>'entry_point' AS entry,p.tenant_id,p.root_run_id,p.principal_id,p.principal_kind
 FROM agent_call_parent_runs p
 WHERE p.id=sqlc.arg(launch)::text::uuid AND p.tenant_id=sqlc.arg(tenant)::text::uuid
 AND p.app_id=sqlc.arg(app)::text::uuid AND p.root_run_id=sqlc.arg(root)::text::uuid
 AND p.principal_id=sqlc.arg(actor)::text::uuid AND p.principal_kind=sqlc.arg(actor_role)
 AND p.parent_agent_id=sqlc.arg(agent)::text::uuid AND p.surface=sqlc.arg(surface)
 AND (sqlc.arg(historical)::boolean OR (p.closed_at IS NULL AND p.deadline_at>timezone('UTC',clock_timestamp())))
 UNION
 SELECT a.id,a.app_id,a.parent_call_id,a.parent_agent_id,a.conversation_id,a.config->>'configuration_id',a.config->>'entry_point',a.tenant_id,a.root_run_id,a.principal_id,a.principal_kind
 FROM lineage l JOIN agent_calls c ON c.id=l.parent_call_id AND c.tenant_id=l.tenant_id AND c.root_run_id=l.root_run_id
 AND c.target_id=l.parent_agent_id AND c.target_kind='dify' AND c.snapshot_id=l.snapshot
 AND c.context_id=l.conversation_id AND c.dispatch_token IS NOT NULL
 AND (c.id=l.id OR c.execution_ref=l.id::text)
 AND ((sqlc.arg(historical)::boolean AND c.execution_ref IS NOT NULL) OR (c.terminal_at IS NULL AND c.stop_requested_at IS NULL
  AND c.status IN ('dispatching','running','outcome_unknown')))
 JOIN agent_call_parent_runs a ON a.id=c.parent_run_id AND a.tenant_id=c.tenant_id AND a.root_run_id=l.root_run_id
 AND a.principal_id=l.principal_id AND a.principal_kind=l.principal_kind
 AND (sqlc.arg(historical)::boolean OR (a.closed_at IS NULL AND a.deadline_at>timezone('UTC',clock_timestamp())))
)
SELECT root.app_id::text AS root_app, coalesce(root.entry,'')::text AS entry,
 origin.enable_api,origin.enable_site,coalesce(u.account_id::text,'')::text AS linked,
 coalesce(m.role,'')::text AS member_role,coalesce(a.maintainer::text,'')::text AS maintainer,
 coalesce(g.created_by::text,'')::text AS creator
FROM lineage root JOIN apps origin ON origin.id=root.app_id AND origin.tenant_id=root.tenant_id AND origin.status='normal'
JOIN apps a ON a.id=sqlc.arg(app)::text::uuid AND a.tenant_id=root.tenant_id AND a.status='normal'
JOIN agents g ON g.id=sqlc.arg(agent)::text::uuid AND g.tenant_id=root.tenant_id AND g.agent_kind='dify_agent' AND g.status='active'
LEFT JOIN end_users u ON u.id=root.principal_id AND u.tenant_id=root.tenant_id AND u.app_id=root.app_id
LEFT JOIN accounts linked ON linked.id=u.account_id
LEFT JOIN tenant_account_joins m ON m.account_id=root.principal_id AND m.tenant_id=root.tenant_id
LEFT JOIN accounts actor ON actor.id=m.account_id
WHERE root.parent_call_id IS NULL
 AND (sqlc.arg(surface)::text='workflow' OR (g.scope<>'workflow_only' AND a.id IN (g.app_id,g.backing_app_id)))
 AND ((root.principal_kind='end_user' AND u.id IS NOT NULL AND (u.account_id IS NULL OR linked.status IN ('active','uninitialized')))
 OR (root.principal_kind='account' AND actor.status='active'));
