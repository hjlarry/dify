-- name: EnterpriseApps :many
-- The page is selected before the per-app publication and usage checks.
-- Never include private Agent backing apps or archived roster entries.
WITH page AS (
 SELECT a.id,a.tenant_id,a.mode,a.name,a.description,a.icon_type,a.icon,a.icon_background,
  a.created_at,a.updated_at,a.created_by,a.workflow_id,a.enable_site,a.enable_api,
  count(*) OVER () AS total,
  row_number() OVER (ORDER BY
   CASE WHEN sqlc.arg(ordering)::text='name.asc' THEN lower(a.name) END,
   CASE WHEN sqlc.arg(ordering)::text='name.desc' THEN lower(a.name) END DESC,
   CASE WHEN sqlc.arg(ordering)::text='created_at.asc' THEN a.created_at END,
   CASE WHEN sqlc.arg(ordering)::text='created_at.desc' THEN a.created_at END DESC,a.id) AS ordinal
 FROM apps a
 WHERE NOT a.is_universal AND a.status='normal'
 AND (a.mode IN ('workflow','advanced-chat','chat','agent-chat') OR (a.mode='agent' AND EXISTS (
  SELECT 1 FROM agents g WHERE g.app_id=a.id AND g.tenant_id=a.tenant_id
   AND g.scope='roster' AND g.source IN ('agent_app','imported') AND g.status='active')))
 AND (sqlc.arg(app)::text='' OR a.id=nullif(sqlc.arg(app)::text,'')::uuid)
 AND (coalesce(cardinality(sqlc.arg(workspaces)::text[]),0)=0 OR a.tenant_id=ANY(sqlc.arg(workspaces)::text[]::uuid[]))
 AND (coalesce(cardinality(sqlc.arg(modes)::text[]),0)=0 OR a.mode=ANY(sqlc.arg(modes)::text[]))
 AND (sqlc.arg(search)::text='' OR strpos(lower(a.name),lower(sqlc.arg(search)::text))>0)
 ORDER BY ordinal
 LIMIT sqlc.arg(page_limit)::integer OFFSET sqlc.arg(page_offset)::integer
)
SELECT p.total::bigint AS total,p.id::text AS id,p.tenant_id::text AS tenant,p.name,p.description,p.mode,
 p.icon_type,p.icon,p.icon_background,p.created_at,p.updated_at,p.enable_site,p.enable_api,
 t.name AS workspace_name,c.id AS creator,c.name AS creator_name,c.email AS creator_email,
 coalesce(w.id::text,v.id::text,'')::text AS published_id,
 coalesce(g.id::text,'')::text AS agent_id,
 calls.invocations::bigint AS invocations,calls.failed::bigint AS failed,
 CASE WHEN sqlc.arg(app)::text<>'' THEN
  CASE WHEN p.mode IN ('workflow','advanced-chat') THEN (
    SELECT r.created_at FROM workflow_runs r WHERE r.app_id=p.id AND r.tenant_id=p.tenant_id
    AND r.triggered_from IN ('app-run','webhook','schedule','plugin') ORDER BY r.created_at DESC LIMIT 1)
  ELSE (SELECT m.created_at FROM messages m WHERE m.app_id=p.id AND m.invoke_from<>'debugger' ORDER BY m.created_at DESC LIMIT 1)
  END END::timestamp AS last_invoked_at
FROM page p
LEFT JOIN tenants t ON t.id=p.tenant_id
LEFT JOIN accounts c ON c.id=p.created_by
LEFT JOIN workflows w ON p.mode IN ('workflow','advanced-chat') AND w.tenant_id=p.tenant_id AND w.id=p.workflow_id AND w.app_id=p.id
LEFT JOIN agents g ON p.mode='agent' AND g.id=(
 SELECT roster.id FROM agents roster WHERE roster.tenant_id=p.tenant_id AND roster.app_id=p.id
 AND roster.scope='roster' AND roster.status='active' AND roster.source IN ('agent_app','imported')
 ORDER BY roster.id LIMIT 1)
LEFT JOIN agent_config_snapshots v ON v.id=g.active_config_snapshot_id AND v.tenant_id=g.tenant_id AND v.agent_id=g.id
 AND EXISTS (SELECT 1 FROM agent_config_revisions rev WHERE rev.tenant_id=g.tenant_id AND rev.agent_id=g.id
  AND rev.current_snapshot_id=v.id
  AND rev.operation IN ('publish_draft','save_current_version','save_new_version','save_new_agent','save_to_roster','restore_version'))
CROSS JOIN LATERAL (
 SELECT count(*) AS invocations,count(*) FILTER (WHERE recent.failure) AS failed FROM (
  SELECT r.status IN ('failed','partial-succeeded') AS failure FROM workflow_runs r
  WHERE p.mode IN ('workflow','advanced-chat') AND r.app_id=p.id AND r.tenant_id=p.tenant_id
   AND r.triggered_from IN ('app-run','webhook','schedule','plugin') AND r.created_at>=sqlc.arg(since)::timestamp
  UNION ALL
  SELECT m.status='error' AS failure FROM messages m
  WHERE p.mode NOT IN ('workflow','advanced-chat') AND m.app_id=p.id AND m.invoke_from<>'debugger'
   AND m.created_at>=sqlc.arg(since)::timestamp
 ) recent
) calls
ORDER BY p.ordinal;

-- name: EnterprisePublication :one
-- A save to the current Agent version can advance its publication timestamp
-- without adding a visible entry to the Studio version history.
WITH history AS (
 SELECT v.id,row_number() OVER (ORDER BY v.version) AS ordinal
 FROM agent_config_snapshots v JOIN agents g ON g.id=v.agent_id AND g.tenant_id=v.tenant_id
 WHERE v.tenant_id=sqlc.arg(tenant)::text::uuid AND v.agent_id=nullif(sqlc.arg(agent)::text,'')::uuid
 AND EXISTS (SELECT 1 FROM agent_config_revisions r WHERE r.tenant_id=v.tenant_id AND r.agent_id=v.agent_id
  AND r.current_snapshot_id=v.id AND (r.operation IN ('publish_draft','save_new_version','save_to_roster','restore_version')
    OR (g.source='imported' AND r.operation='import_package')))
)
SELECT (CASE WHEN a.mode IN ('workflow','advanced-chat') THEN (
  SELECT count(*) FROM workflows h WHERE h.tenant_id=a.tenant_id AND h.app_id=a.id AND h.version<>'draft')
  ELSE (SELECT count(*) FROM history) END)::bigint AS versions,
 w.version,w.version_number,w.marked_name,w.marked_comment,w.created_at AS workflow_created,
 v.version_note,v.created_at AS snapshot_created,
 (SELECT max(r.created_at) FROM agent_config_revisions r WHERE r.tenant_id=v.tenant_id AND r.agent_id=v.agent_id
  AND r.current_snapshot_id=v.id)::timestamp AS revised,
 coalesce((SELECT ordinal FROM history WHERE history.id=v.id),0)::bigint AS snapshot_number,
 c.id AS creator,c.name AS creator_name,c.email AS creator_email,
 (CASE WHEN a.mode='workflow' THEN coalesce(w.graph,'{}') ELSE '{}' END)::text AS graph,
 s.code,m.status AS mcp_status,m.server_code,
 (SELECT count(*) FROM api_tokens k WHERE k.type='app' AND k.app_id=a.id)::bigint AS api_keys
FROM apps a
LEFT JOIN workflows w ON w.id=nullif(sqlc.arg(published)::text,'')::uuid AND w.tenant_id=a.tenant_id AND w.app_id=a.id
LEFT JOIN agent_config_snapshots v ON v.id=nullif(sqlc.arg(published)::text,'')::uuid AND v.tenant_id=a.tenant_id
 AND v.agent_id=nullif(sqlc.arg(agent)::text,'')::uuid
LEFT JOIN accounts c ON c.id=coalesce(w.created_by,v.created_by)
LEFT JOIN sites s ON s.app_id=a.id
LEFT JOIN app_mcp_servers m ON m.app_id=a.id AND m.tenant_id=a.tenant_id
WHERE a.tenant_id=sqlc.arg(tenant)::text::uuid AND a.id=sqlc.arg(app)::text::uuid LIMIT 1;

-- name: EnterpriseTriggers :many
SELECT t.id::text AS id,t.node_id,t.title,t.trigger_type,t.provider_name,t.status,h.webhook_id
FROM app_triggers t LEFT JOIN workflow_webhook_triggers h
 ON t.trigger_type='trigger-webhook' AND h.tenant_id=t.tenant_id AND h.app_id=t.app_id AND h.node_id=t.node_id
WHERE t.tenant_id=sqlc.arg(tenant)::text::uuid AND t.app_id=sqlc.arg(app)::text::uuid
ORDER BY t.created_at DESC,t.id DESC;

-- name: EnterpriseExportScope :one
-- Resolve the tenant inside the administration boundary. Version selection
-- is still scoped by both tenant and app when the DSL is read.
SELECT a.tenant_id::text AS tenant,a.mode,coalesce(w.version='draft',false)::boolean AS is_draft
FROM apps a LEFT JOIN workflows w ON a.mode IN ('workflow','advanced-chat') AND w.app_id=a.id AND w.tenant_id=a.tenant_id
 AND w.id=nullif(sqlc.arg(version_id)::text,'')::uuid
WHERE a.id=sqlc.arg(app)::text::uuid AND NOT a.is_universal
 AND a.mode IN ('workflow','advanced-chat','chat','agent-chat','agent');
